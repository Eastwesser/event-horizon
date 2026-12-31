package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Job is a durable fulfillment record keyed by purchase UUID (WMS idempotency key).
type Job struct {
	PurchaseUUID string    `json:"purchase_uuid"`
	UserUUID     string    `json:"user_uuid"`
	ItemUUID     string    `json:"item_uuid"`
	State        string    `json:"state"` // assembling | fulfilled
	UpdatedAt    time.Time `json:"updated_at"`
}

// JobStore persists in-flight assembly so a crash between paid and fulfilled can resume.
type JobStore struct {
	path string
	mu   sync.Mutex
	jobs map[string]Job
}

func OpenJobStore(path string) (*JobStore, error) {
	s := &JobStore{path: path, jobs: make(map[string]Job)}
	if path == "" {
		return s, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil && filepath.Dir(path) != "." {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if len(raw) == 0 {
		return s, nil
	}
	var list []Job
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	for _, j := range list {
		s.jobs[j.PurchaseUUID] = j
	}
	return s, nil
}

func (s *JobStore) Get(id string) (Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	return j, ok
}

func (s *JobStore) Put(j Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.UpdatedAt = time.Now().UTC()
	s.jobs[j.PurchaseUUID] = j
	return s.flushLocked()
}

func (s *JobStore) Pending() []Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Job
	for _, j := range s.jobs {
		if j.State != "fulfilled" {
			out = append(out, j)
		}
	}
	return out
}

func (s *JobStore) flushLocked() error {
	if s.path == "" {
		return nil
	}
	list := make([]Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		list = append(list, j)
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}
