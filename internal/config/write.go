package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ficaa1/micko/internal/privatefile"
	"gopkg.in/yaml.v3"
)

var profileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// CheckProfileName reports why name cannot be used as a profile key.
func CheckProfileName(name string) error {
	if !profileName.MatchString(name) {
		return fmt.Errorf("profile name must contain letters, digits, dots, underscores or hyphens and start with a letter or digit")
	}
	return nil
}

// AddProfile validates and appends a profile without replacing an existing name.
// YAML nodes retain unrelated fields and comments; encoding may change spacing.
func AddProfile(path, name string, profile Profile) error {
	return writeProfile(path, "", name, profile)
}

func UpdateProfile(path, name string, profile Profile) error {
	if err := CheckProfileName(name); err != nil {
		return err
	}
	return SaveProfile(path, name, name, profile)
}

func SaveProfile(path, oldName, newName string, profile Profile) error {
	if oldName == "" {
		return fmt.Errorf("existing profile name is required")
	}
	return writeProfile(path, oldName, newName, profile)
}

func writeProfile(path, oldName, newName string, profile Profile) error {
	if oldName == "" || oldName != newName {
		if err := CheckProfileName(newName); err != nil {
			return err
		}
	}
	return mutateConfig(path, func(root mapping) error {
		profiles, err := root.child("profiles")
		if err != nil {
			return err
		}
		if oldName != newName && profiles.get(newName) != nil {
			return fmt.Errorf("profile %q already exists", newName)
		}
		if oldName != "" {
			i := profiles.index(oldName)
			if i < 0 {
				return fmt.Errorf("profile %q not found in config", oldName)
			}
			profiles.Content[i].Value = newName
			if oldName != newName {
				if err := root.replaceDefault(oldName, newName); err != nil {
					return err
				}
			}
		}
		if old := profiles.get(newName); old != nil && old.Kind == yaml.MappingNode {
			var entry struct {
				Profile `yaml:",inline"`
				Extra   map[string]yaml.Node `yaml:",inline"`
			}
			if err := old.Decode(&entry); err != nil {
				return err
			}
			entry.Profile = profile
			return profiles.set(newName, entry)
		}
		return profiles.set(newName, profile)
	}, func(data []byte) error {
		_, err := Load(data, Options{Profile: newName})
		if err != nil {
			return fmt.Errorf("profile validation failed: %w", err)
		}
		return nil
	})
}

func DeleteProfile(path, name string) error {
	return mutateConfig(path, func(root mapping) error {
		profiles, err := root.child("profiles")
		if err != nil {
			return err
		}
		if profiles.get(name) == nil {
			return fmt.Errorf("profile %q not found in config", name)
		}
		profiles.remove(name)
		return root.replaceDefault(name, "")
	}, nil)
}

func SetCurrentProfile(path, name string) error {
	return mutateConfig(path, func(root mapping) error { return root.setDefault(name) }, nil)
}

func (m mapping) replaceDefault(oldName, newName string) error {
	node := m.get("currentProfile")
	if node == nil {
		return nil
	}
	var current string
	if err := node.Decode(&current); err != nil {
		return err
	}
	if current == oldName {
		return m.setDefault(newName)
	}
	return nil
}

func (m mapping) setDefault(name string) error {
	if name == "" {
		m.remove("currentProfile")
		return nil
	}
	var f File
	if err := m.Decode(&f); err != nil {
		return err
	}
	if _, ok := f.Profiles[name]; !ok {
		return fmt.Errorf("currentProfile: profile %q not found", name)
	}
	return m.set("currentProfile", name)
}

func UpdateGlobalSettings(path string, s GlobalSettings, knownSkins []string) error {
	f := File{RefreshIntervalRaw: s.RefreshInterval}
	if s.RefreshInterval != "" {
		d, err := f.refreshInterval()
		if err != nil {
			return err
		}
		if d < MinRefreshInterval || d > MaxRefreshInterval {
			return fmt.Errorf("refreshInterval must be between %s and %s", MinRefreshInterval, MaxRefreshInterval)
		}
	}
	mascot, err := ParseMascot(s.Mascot)
	if err != nil {
		return err
	}
	n := notifyFile{Via: s.NotifyVia}
	if _, err := n.parse(); err != nil {
		return err
	}
	return mutateConfig(path, func(root mapping) error {
		if err := root.setDefault(s.CurrentProfile); err != nil {
			return err
		}
		notifications, err := root.child("notifications")
		if err != nil {
			return err
		}
		for _, field := range []struct {
			m     mapping
			key   string
			value any
			keep  bool
		}{
			{root, "refreshInterval", s.RefreshInterval, s.RefreshInterval != ""},
			{root, "skin", s.Skin, s.Skin != ""},
			{root, "mascot", string(mascot), mascot != MascotOff},
			{root, "journal", false, s.Journal != nil && !*s.Journal},
			{root, "redactValues", true, s.RedactValues},
			{notifications, "suspended", true, s.NotifySuspended},
			{notifications, "watched", false, s.NotifyWatched != nil && !*s.NotifyWatched},
			{notifications, "via", s.NotifyVia, s.NotifyVia != nil},
			{notifications, "sound", s.NotifySound, s.NotifySound != "" && s.NotifySound != DefaultNotifySound},
			{notifications, "activate", s.NotifyActivate, s.NotifyActivate != ""},
		} {
			if field.keep {
				if err := field.m.set(field.key, field.value); err != nil {
					return err
				}
			} else {
				field.m.remove(field.key)
			}
		}
		if len(notifications.Content) == 0 {
			root.remove("notifications")
		}
		return nil
	}, func(data []byte) error { return ValidateSkins(data, knownSkins) })
}

type mapping struct{ *yaml.Node }

func (m mapping) index(key string) int {
	for i := 0; i < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

func (m mapping) get(key string) *yaml.Node {
	if i := m.index(key); i >= 0 {
		return m.Content[i+1]
	}
	return nil
}

func (m mapping) remove(key string) {
	if i := m.index(key); i >= 0 {
		m.Content = slices.Delete(m.Content, i, i+2)
	}
}

func (m mapping) set(key string, value any) error {
	var node yaml.Node
	if err := node.Encode(value); err != nil {
		return err
	}
	if prev := m.get(key); prev != nil {
		keepComments(prev, &node)
		*prev = node
	} else {
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, &node)
	}
	return nil
}

func (m mapping) child(key string) (mapping, error) {
	node := m.get(key)
	if node == nil || node.Tag == "!!null" {
		if err := m.set(key, map[string]any{}); err != nil {
			return mapping{}, err
		}
		node = m.get(key)
		node.Style = 0
	}
	child := mapping{node}
	if node.Kind != yaml.MappingNode || child.get("<<") != nil {
		return mapping{}, fmt.Errorf("%s must be a YAML mapping without aliases or merges", key)
	}
	return child, nil
}

func mutateConfig(path string, edit func(mapping) error, validate func([]byte) error) error {
	if path == "" {
		return fmt.Errorf("this session has no config file to edit")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	lock, err := os.OpenFile(path+".lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("lock config (another setup may be saving): %w", err)
	}
	defer os.Remove(path + ".lock")
	if err := lock.Close(); err != nil {
		return err
	}
	if st, err := os.Lstat(path); err == nil && !st.Mode().IsRegular() {
		return fmt.Errorf("config must be a regular file, not a symlink or directory")
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	before, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read config: %w", err)
	}
	var doc yaml.Node
	if len(bytes.TrimSpace(before)) != 0 {
		dec := yaml.NewDecoder(bytes.NewReader(before))
		if err := dec.Decode(&doc); err != nil && err != io.EOF {
			return fmt.Errorf("config YAML could not be parsed")
		}
		var extra yaml.Node
		if err := dec.Decode(&extra); err != io.EOF {
			return fmt.Errorf("config must contain one YAML document")
		}
	}
	if doc.Kind == 0 {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map", HeadComment: string(bytes.TrimSpace(before))}}}
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("config must be a YAML mapping")
	}
	root := mapping{doc.Content[0]}
	if root.get("<<") != nil {
		return fmt.Errorf("top-level YAML merges require manual configuration")
	}
	// YAML attaches the file header to its first key.
	var header *yaml.Node
	if len(root.Content) > 0 {
		header = root.Content[0]
	}
	if err := edit(root); err != nil {
		return err
	}
	if header != nil && header.HeadComment != "" && !slices.Contains(root.Content, header) {
		root.HeadComment = strings.TrimSpace(root.HeadComment + "\n" + header.HeadComment)
	}
	data, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	var file File
	if err := yaml.Unmarshal(data, &file); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	if validate != nil {
		if err := validate(data); err != nil {
			return err
		}
	}
	tmp, err := privatefile.WriteTemp(filepath.Dir(path), ".micko-*.yaml", data)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	latest, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if !bytes.Equal(before, latest) {
		return fmt.Errorf("config changed during setup; refusing overwrite, run setup again")
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	return nil
}

// Keep notes on fields that survive an edit.
func keepComments(old, next *yaml.Node) {
	next.Anchor = old.Anchor
	next.HeadComment, next.LineComment, next.FootComment = old.HeadComment, old.LineComment, old.FootComment
	if old.Kind != next.Kind {
		return
	}
	switch next.Kind {
	case yaml.MappingNode:
		for i := 0; i < len(next.Content); i += 2 {
			for j := 0; j < len(old.Content); j += 2 {
				if next.Content[i].Value == old.Content[j].Value {
					next.Content[i] = old.Content[j]
					keepComments(old.Content[j+1], next.Content[i+1])
					break
				}
			}
		}
	case yaml.SequenceNode:
		for _, ns := range next.Content {
			for _, prev := range old.Content {
				if prev.Kind == yaml.ScalarNode && prev.Value == ns.Value {
					keepComments(prev, ns)
					break
				}
			}
		}
	}
}
