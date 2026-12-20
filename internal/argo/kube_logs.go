package argo

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/ficaa1/micko/internal/core"
)

const (
	workflowLabel = "workflows.argoproj.io/workflow"
	maxPodStreams = 5
)

type podContainer struct{ Name string }

type logPod struct {
	Metadata struct {
		Name, Namespace, UID string
		Labels               map[string]string
		OwnerReferences      []struct {
			APIVersion, Kind, Name, UID string
			Controller                  bool
		}
	}
	Spec struct {
		Containers, InitContainers, EphemeralContainers []podContainer
	}
	Status struct{ Phase string }
}

// Labels narrow the list, but only the controller UID distinguishes runs that share a name.
func (p logPod) matches(req core.LogRequest) bool {
	m := p.Metadata
	if m.UID == "" || !kubeName.MatchString(m.Name) || m.Namespace != req.Ref.Namespace ||
		m.Labels[workflowLabel] != req.Ref.Name || (req.PodName != "" && req.PodName != m.Name) {
		return false
	}
	for _, owner := range m.OwnerReferences {
		if owner.Controller && owner.APIVersion == "argoproj.io/v1alpha1" && owner.Kind == "Workflow" &&
			owner.Name == req.Ref.Name && owner.UID == req.Ref.UID {
			return p.hasContainer(req.Container)
		}
	}
	return false
}

func (p logPod) hasContainer(name string) bool {
	for _, group := range [][]podContainer{p.Spec.Containers, p.Spec.InitContainers, p.Spec.EphemeralContainers} {
		for _, c := range group {
			if c.Name == name {
				return true
			}
		}
	}
	return false
}

func (c *Client) streamKubeLogs(ctx context.Context, req core.LogRequest, cb func(core.LogRecord) error) error {
	if req.Ref.UID == "" || req.Ref.Namespace == "" || !kubeName.MatchString(req.Ref.Name) || req.Container == "" {
		return core.ErrInvalidf("Kubernetes logs require a workflow identity and container")
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	records := make(chan core.LogRecord)
	go func() {
		defer close(records)
		var streams sync.WaitGroup
		defer streams.Wait()
		live := make(chan struct{}, maxPodStreams)
		finite := make(chan struct{}, maxPodStreams)
		err := c.discoverLogPods(ctx, req, func(pod logPod) error {
			scope := req
			scope.PodName = pod.Metadata.Name
			scope.Follow = req.Follow && pod.Status.Phase != "Succeeded" && pod.Status.Phase != "Failed"
			slots := finite
			if scope.Follow {
				// A live stream may never free its slot for the next pod.
				slots = live
				select {
				case live <- struct{}{}:
				default:
					return core.NewAPIError(core.ErrUnsupported, 0, "more than five live Kubernetes log streams, open one pod or refresh after completion")
				}
			} else {
				select {
				case finite <- struct{}{}:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			streams.Go(func() {
				defer func() { <-slots }()
				if err := c.readPodLogs(ctx, scope, records); err != nil {
					cancel(err)
				}
			})
			return nil
		})
		if err != nil {
			cancel(err)
		}
	}()
	for record := range records {
		if ctx.Err() == nil {
			record.KubeContext = c.kube.ContextName()
			if err := cb(record); err != nil {
				cancel(err)
			}
		}
	}
	return context.Cause(ctx)
}

func (c *Client) discoverLogPods(ctx context.Context, req core.LogRequest, start func(logPod) error) error {
	seen := map[string]bool{}
	follow := req.Follow
	for {
		pods, err := c.logPods(ctx, req)
		if err != nil {
			return err
		}
		matched := false
		for _, pod := range pods {
			if !pod.matches(req) {
				continue
			}
			matched = true
			if seen[pod.Metadata.UID] || pod.Status.Phase == "Pending" {
				continue
			}
			if err := start(pod); err != nil {
				return err
			}
			seen[pod.Metadata.UID] = true
		}
		if !follow || (req.PodName != "" && (!matched || len(seen) > 0)) {
			if len(seen) == 0 {
				return core.NewAPIError(core.ErrNotFound, 0, "no matching pod and container for this workflow in the fallback kube context")
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Second):
		}
		summary, err := c.GetSummary(ctx, req.Ref)
		if err != nil {
			return err
		}
		// Include pods that appeared between the last poll and workflow completion.
		follow = !core.FinishedPhase(summary.Phase)
	}
}

func (c *Client) logPods(ctx context.Context, req core.LogRequest) ([]logPod, error) {
	path, err := kubePath("pods", req.Ref.Namespace, req.PodName, nil)
	if err != nil {
		return nil, err
	}
	if req.PodName != "" {
		body, err := c.kube.Get(ctx, path)
		if err != nil {
			return nil, err
		}
		var pod logPod
		if json.Unmarshal(body, &pod) != nil {
			return nil, core.ErrProtocalf("invalid Kubernetes pod")
		}
		return []logPod{pod}, nil
	}
	query := url.Values{"labelSelector": {workflowLabel + "=" + req.Ref.Name}, "limit": {"100"}}
	var pods []logPod
	for range kindMaxPages {
		body, err := c.kube.Get(ctx, path+"?"+query.Encode())
		if err != nil {
			return nil, err
		}
		var page struct {
			Metadata struct{ Continue string }
			Items    []logPod
		}
		if json.Unmarshal(body, &page) != nil {
			return nil, core.ErrProtocalf("invalid Kubernetes pod list")
		}
		pods = append(pods, page.Items...)
		if page.Metadata.Continue == "" {
			return pods, nil
		}
		query.Set("continue", page.Metadata.Continue)
	}
	return nil, core.ErrProtocalf("too many Kubernetes pods, open one pod's logs")
}

func (c *Client) readPodLogs(ctx context.Context, req core.LogRequest, out chan<- core.LogRecord) error {
	path, err := kubePath("pods", req.Ref.Namespace, req.PodName, nil)
	if err != nil {
		return err
	}
	q := url.Values{"container": {req.Container}, "timestamps": {"true"}}
	if req.Follow {
		q.Set("follow", "true")
	}
	if req.TailLines > 0 {
		q.Set("tailLines", strconv.FormatInt(req.TailLines, 10))
	}
	if !req.SinceTime.IsZero() {
		q.Set("sinceTime", req.SinceTime.UTC().Format(time.RFC3339Nano))
	}
	return c.kube.Stream(ctx, path+"/log?"+q.Encode(), func(r io.Reader) error {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 64<<10), maxLogRecordBytes)
		for scanner.Scan() {
			err := emitRecord(ctx, req, scanner.Text(), req.PodName, c.now(), func(record core.LogRecord) error {
				select {
				case out <- record:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			if err != nil {
				return err
			}
		}
		if scanner.Err() != nil {
			return core.NewAPIError(core.ErrUnavailable, 0, "Kubernetes log stream failed or a line exceeded 2 MiB")
		}
		return nil
	})
}
