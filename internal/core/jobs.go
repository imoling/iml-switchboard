package core

import (
	"errors"
	"slices"
	"sort"
	"sync"
	"time"
)

// MemJobStore 是内存任务表，变化写回账本。
type MemJobStore struct {
	mu       sync.RWMutex
	jobs     map[string]*Job
	ledger   *Ledger
	onChange func(*Job)
}

// NewJobStore 创建任务表，并从账本恢复。
func NewJobStore(l *Ledger, onChange func(*Job)) *MemJobStore {
	s := &MemJobStore{jobs: map[string]*Job{}, ledger: l, onChange: onChange}
	if l != nil {
		if saved, err := l.LoadJobs(); err == nil {
			for _, j := range saved {
				if j.Status == "queued" || j.Status == "submitted" || j.Status == "running" {
					j.Status = "failed"
					j.Error = "服务重启，任务中断"
					j.UpdatedAt = time.Now()
					_ = l.SaveJob(j)
				}
				s.jobs[j.ID] = j
			}
		}
	}
	return s
}

// cloneJob 保留内部重试上下文，同时隔离所有可变字段。
func cloneJob(j *Job) *Job {
	cp := *j
	cp.RetryOptions = slices.Clone(j.RetryOptions)
	if j.Task != nil {
		t := *j.Task
		t.Tools = slices.Clone(t.Tools)
		t.ToolChoice = slices.Clone(t.ToolChoice)
		t.RefImages = slices.Clone(t.RefImages)
		t.Messages = slices.Clone(t.Messages)
		for i := range t.Messages {
			m := &t.Messages[i]
			m.Images = slices.Clone(m.Images)
			m.ToolCalls = slices.Clone(m.ToolCalls)
		}
		cp.Task = &t
	}
	return &cp
}

// saveLocked 发布独立的只读版本；账本写入与表内变更同序。
func (s *MemJobStore) saveLocked(id string, j *Job) {
	s.jobs[id] = cloneJob(j)
	if s.ledger != nil {
		_ = s.ledger.SaveJob(j)
	}
}

func (s *MemJobStore) notify(j *Job) {
	if s.onChange != nil {
		s.onChange(cloneJob(j))
	}
}

// Put 写入调用方提供的任务快照。
func (s *MemJobStore) Put(j *Job) error {
	j = cloneJob(j)
	s.mu.Lock()
	if j.CreatedAt.IsZero() {
		j.CreatedAt = time.Now()
	}
	j.UpdatedAt = time.Now()
	s.saveLocked(j.ID, j)
	s.mu.Unlock()
	s.notify(j)
	return nil
}

// Get 读取。
func (s *MemJobStore) Get(id string) (*Job, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	j, ok := s.jobs[id]
	if !ok {
		return nil, false
	}
	return cloneJob(j), true
}

// List 按时间倒序列出；kind 为空列全部。
func (s *MemJobStore) List(kind Kind) []*Job {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []*Job{}
	for _, j := range s.jobs {
		if kind == "" || j.Kind == kind {
			out = append(out, cloneJob(j))
		}
	}
	sort.Slice(out, func(i, k int) bool { return out[i].CreatedAt.After(out[k].CreatedAt) })
	return out
}

// Active 是还没结束的任务数。
func (s *MemJobStore) Active() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, j := range s.jobs {
		if j.Status == "queued" || j.Status == "submitted" || j.Status == "running" {
			n++
		}
	}
	return n
}

// Update 在锁内修改。
func (s *MemJobStore) Update(id string, fn func(*Job)) (*Job, error) {
	s.mu.Lock()
	j, ok := s.jobs[id]
	if !ok {
		s.mu.Unlock()
		return nil, errors.New("任务不存在")
	}
	draft := cloneJob(j)
	fn(draft)
	draft.UpdatedAt = time.Now()
	s.saveLocked(id, draft)
	snapshot := s.jobs[id]
	s.mu.Unlock()
	s.notify(snapshot)
	return cloneJob(snapshot), nil
}

// Delete 删掉一条任务记录（只删记录，不删产物）。
func (s *MemJobStore) Delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.jobs, id)
	if s.ledger != nil {
		_ = s.ledger.DeleteJob(id)
	}
}
