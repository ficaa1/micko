package argo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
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
		send := func(r core.LogRecord) error {
			select {
			case records <- r:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if err := c.followPods(ctx, req, &streams, send); err != nil {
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

// Long-lived follows and snapshots have separate slots so a busy pod never starves another.
func (c *Client) followPods(ctx context.Context, req core.LogRequest, streams *sync.WaitGroup, send func(core.LogRecord) error) error {
	live := make(chan struct{}, maxPodStreams)
	finite := make(chan struct{}, maxPodStreams)
	cursors := map[string]*podCursor{}
	follow := req.Follow
	var snapshots sync.WaitGroup
	defer snapshots.Wait()
	for {
		pods, err := c.logPods(ctx, req)
		if err != nil {
			ae := core.AsAPIError(err)
			if req.PodName == "" || !follow || ae == nil || ae.Kind != core.ErrNotFound {
				return err
			}
		}
		for _, pod := range pods {
			if !pod.matches(req) {
				if req.PodName != "" {
					return noMatchingPod()
				}
				continue
			}
			if pod.Status.Phase == "Pending" {
				continue
			}
			uid := pod.Metadata.UID
			cursor, seen := cursors[uid]
			if seen && !cursor.resume.Swap(false) {
				continue
			}
			if !seen {
				cursor = &podCursor{}
				cursors[uid] = cursor
			}
			scope := req
			scope.PodName = pod.Metadata.Name
			running := follow && !core.FinishedPhase(pod.Status.Phase)
			scope.Follow = running
			if req.PodName != "" {
				return c.readPodLogs(ctx, scope, cursor, send)
			}
			read := func() {
				cursor.err = c.readPodLogs(ctx, scope, cursor, send)
				if cursor.err != nil && ctx.Err() == nil {
					msg := "could not read Kubernetes logs"
					if ae := core.AsAPIError(cursor.err); ae != nil {
						msg = ae.Message
					}
					_ = emitRecord(ctx, scope, "["+scope.PodName+": "+msg+"]", scope.PodName, c.now(), send)
				}
				// Publish the cursor only after its reader has stopped updating it.
				cursor.resume.Store(running && !errors.Is(cursor.err, core.ErrKubeAccess))
			}
			if scope.Follow {
				select {
				case live <- struct{}{}:
					streams.Go(func() {
						defer func() { <-live }()
						read()
					})
					continue
				default:
					scope.Follow = false
				}
			}
			select {
			case finite <- struct{}{}:
			case <-ctx.Done():
				return ctx.Err()
			}
			snapshots.Go(func() {
				defer func() { <-finite }()
				read()
			})
		}
		snapshots.Wait()
		if !follow {
			streams.Wait()
			return podLogOutcome(cursors)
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

// Keep a partial transcript usable, but never cache an entirely failed read as complete.
func podLogOutcome(cursors map[string]*podCursor) error {
	if len(cursors) == 0 {
		return noMatchingPod()
	}
	var err error
	for _, cursor := range cursors {
		if cursor.err == nil {
			return nil
		}
		err = cursor.err
	}
	return err
}

func noMatchingPod() error {
	return core.NewAPIError(core.ErrNotFound, 0, "no matching pod and container for this workflow in the fallback kube context")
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
	err = c.kubePages(ctx, path, query, 0, func(body []byte) (string, error) {
		var page struct {
			Metadata struct{ Continue string }
			Items    []logPod
		}
		if json.Unmarshal(body, &page) != nil {
			return "", core.ErrProtocalf("invalid Kubernetes pod list")
		}
		pods = append(pods, page.Items...)
		return page.Metadata.Continue, nil
	})
	return pods, err
}

// sinceTime is inclusive and may round down to whole seconds. Several lines can share one timestamp.
type podCursor struct {
	stamp  time.Time
	count  int
	resume atomic.Bool
	err    error
}

func (c *Client) readPodLogs(ctx context.Context, req core.LogRequest, cursor *podCursor, send func(core.LogRecord) error) error {
	stamp, skip := cursor.stamp, cursor.count
	if skip > 0 {
		req.SinceTime = stamp
		req.TailLines = 0
	}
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
		reader := bufioReader(r)
		for {
			line, err := readStreamLine(reader)
			if err != nil && !errors.Is(err, io.EOF) {
				return core.NewAPIError(core.ErrUnavailable, 0, "Kubernetes log stream failed")
			}
			if len(line) > 0 {
				oversize := len(line) > maxLogRecordBytes
				if oversize {
					line = line[:64]
				}
				content := string(bytes.TrimSuffix(bytes.TrimSuffix(line, []byte("\n")), []byte("\r")))
				if err := emitRecord(ctx, req, content, req.PodName, c.now(), func(r core.LogRecord) error {
					if r.SourceTime.Before(stamp) {
						return nil
					}
					if skip > 0 && r.SourceTime.Equal(stamp) {
						skip--
						return nil
					}
					if !cursor.stamp.Equal(r.SourceTime) {
						cursor.stamp, cursor.count = r.SourceTime, 0
					}
					cursor.count++
					if oversize {
						r.Content = oversizeRecordMarker
					}
					return send(r)
				}); err != nil {
					return err
				}
			}
			if err != nil {
				return nil
			}
		}
	})
}
