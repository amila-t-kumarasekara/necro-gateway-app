// Package registry stores services and tools, persists them to a JSON file
// (secrets encrypted with AES-GCM) and fans out change events.
package registry

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"necro-gateway/internal/domain"
)

// ErrNotFound is returned for unknown services or tools.
var ErrNotFound = errors.New("not found")

// Event kinds.
const (
	EventToolsChanged = "tools_changed"
)

// Registry is the in-memory source of truth with optional file persistence.
type Registry struct {
	mu       sync.RWMutex
	services map[string]*domain.Service // by slug
	tools    map[string]*domain.Tool    // by tool name
	path     string
	key      []byte
	subs     map[int]chan string
	nextSub  int
}

// New creates a registry. path "" disables persistence; secret derives the
// encryption key for stored credentials.
func New(path, secret string) *Registry {
	k := sha256.Sum256([]byte(secret))
	return &Registry{services: map[string]*domain.Service{}, tools: map[string]*domain.Tool{}, path: path,
		key: k[:], subs: map[int]chan string{}}
}

// Subscribe returns a channel of change events and a cancel func.
func (r *Registry) Subscribe() (<-chan string, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id := r.nextSub
	r.nextSub++
	ch := make(chan string, 8)
	r.subs[id] = ch
	return ch, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if c, ok := r.subs[id]; ok {
			delete(r.subs, id)
			close(c)
		}
	}
}

func (r *Registry) emit(ev string) {
	for _, c := range r.subs {
		select {
		case c <- ev:
		default:
		}
	}
}

// Put inserts or replaces a service and its tools.
func (r *Registry) Put(s *domain.Service) error {
	r.mu.Lock()
	if old, ok := r.services[s.Slug]; ok {
		for _, t := range old.Tools {
			delete(r.tools, t.Name)
		}
	}
	for _, t := range s.Tools {
		if other, ok := r.tools[t.Name]; ok && other.ServiceSlug != s.Slug {
			r.mu.Unlock()
			return fmt.Errorf("tool name %s already used by service %s", t.Name, other.ServiceSlug)
		}
	}
	r.services[s.Slug] = s
	for _, t := range s.Tools {
		r.tools[t.Name] = t
	}
	r.emit(EventToolsChanged)
	r.mu.Unlock()
	return r.Save()
}

// Delete removes a service.
func (r *Registry) Delete(slug string) error {
	r.mu.Lock()
	s, ok := r.services[slug]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	for _, t := range s.Tools {
		delete(r.tools, t.Name)
	}
	delete(r.services, slug)
	r.emit(EventToolsChanged)
	r.mu.Unlock()
	return r.Save()
}

// Service returns a service by slug.
func (r *Registry) Service(slug string) (*domain.Service, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.services[slug]
	if !ok {
		return nil, ErrNotFound
	}
	return snapshot(s), nil
}

// snapshot copies a service so callers can read it without racing writers.
func snapshot(s *domain.Service) *domain.Service {
	cp := *s
	cp.Log = append([]domain.LogEntry(nil), s.Log...)
	cp.Tools = append([]*domain.Tool(nil), s.Tools...)
	return &cp
}

// Mutate changes a service in memory without persisting (used for discovery logs).
func (r *Registry) Mutate(slug string, fn func(*domain.Service)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.services[slug]; ok {
		fn(s)
	}
}

// Services lists services sorted by slug.
func (r *Registry) Services() []*domain.Service {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*domain.Service, 0, len(r.services))
	for _, s := range r.services {
		out = append(out, snapshot(s))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

// Tool looks up a tool and its service.
func (r *Registry) Tool(name string) (*domain.Tool, *domain.Service, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	if !ok {
		return nil, nil, ErrNotFound
	}
	return t, snapshot(r.services[t.ServiceSlug]), nil
}

// Tools lists enabled tools (optionally for one service) sorted by name.
func (r *Registry) Tools(slug string, includeDisabled bool) []*domain.Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []*domain.Tool
	for _, t := range r.tools {
		if slug != "" && t.ServiceSlug != slug {
			continue
		}
		if !t.Enabled && !includeDisabled {
			continue
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Update mutates a service under the write lock, then persists.
func (r *Registry) Update(slug string, fn func(*domain.Service)) error {
	r.mu.Lock()
	s, ok := r.services[slug]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	fn(s)
	r.mu.Unlock()
	return r.Save()
}

// UpdateTool mutates a tool under the write lock, then persists and notifies.
func (r *Registry) UpdateTool(name string, fn func(*domain.Tool)) error {
	r.mu.Lock()
	t, ok := r.tools[name]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	fn(t)
	r.emit(EventToolsChanged)
	r.mu.Unlock()
	return r.Save()
}

// Touch emits a change event without modifying state.
func (r *Registry) Touch() {
	r.mu.Lock()
	r.emit(EventToolsChanged)
	r.mu.Unlock()
}

// ---------- persistence ----------

type diskFile struct {
	Version  int               `json:"version"`
	Saved    time.Time         `json:"saved"`
	Services []*domain.Service `json:"services"`
	Secrets  map[string]string `json:"secrets,omitempty"` // slug -> AES-GCM(base64) of AuthConfig JSON
}

func (r *Registry) seal(plain []byte) (string, error) {
	blk, err := aes.NewCipher(r.key)
	if err != nil {
		return "", err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(g.Seal(nonce, nonce, plain, nil)), nil
}

func (r *Registry) open(enc string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(r.key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	if len(raw) < g.NonceSize() {
		return nil, errors.New("ciphertext too short")
	}
	return g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], nil)
}

// Save writes the registry to disk (no-op without a path).
func (r *Registry) Save() error {
	if r.path == "" {
		return nil
	}
	r.mu.RLock()
	df := diskFile{Version: 1, Saved: time.Now(), Secrets: map[string]string{}}
	for _, s := range r.services {
		cp := *s
		if s.Auth != nil {
			b, _ := json.Marshal(s.Auth)
			enc, err := r.seal(b)
			if err != nil {
				r.mu.RUnlock()
				return err
			}
			df.Secrets[s.Slug] = enc
			cp.Auth = nil
		}
		df.Services = append(df.Services, &cp)
	}
	r.mu.RUnlock()
	sort.Slice(df.Services, func(i, j int) bool { return df.Services[i].Slug < df.Services[j].Slug })
	b, err := json.MarshalIndent(df, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o755); err != nil {
		return err
	}
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.path)
}

// Load reads the registry from disk; a missing file is not an error.
func (r *Registry) Load() error {
	if r.path == "" {
		return nil
	}
	b, err := os.ReadFile(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var df diskFile
	if err := json.Unmarshal(b, &df); err != nil {
		return fmt.Errorf("registry file %s: %w", r.path, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range df.Services {
		if enc, ok := df.Secrets[s.Slug]; ok {
			if plain, err := r.open(enc); err == nil {
				var a domain.AuthConfig
				if json.Unmarshal(plain, &a) == nil {
					s.Auth = &a
				}
			}
		}
		if s.Status == "discovering" {
			s.Status = "error"
		}
		r.services[s.Slug] = s
		for _, t := range s.Tools {
			r.tools[t.Name] = t
		}
	}
	return nil
}
