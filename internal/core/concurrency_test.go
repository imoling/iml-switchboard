package core

import (
	"reflect"
	"sync"
	"testing"
)

func TestDriverConcurrentRegistry(t *testing.T) {
	r := &Router{drivers: map[LaneID]Driver{}}
	first := &fakeDriver{id: LaneAPI}
	next := &fakeDriver{id: LaneAPI}
	r.Register(first)
	old := r.DriverSnapshot(LaneAPI)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Go(func() {
			for range 200 {
				r.Register(next)
				if d, ok := r.Driver(LaneAPI); !ok || d != next {
					t.Error("registered driver missing")
					return
				}
				snapshot := r.DriverSnapshot(LaneAPI)
				if snapshot[LaneAPI] != next {
					t.Error("unexpected snapshot")
					return
				}
				delete(snapshot, LaneAPI)
			}
		})
	}
	wg.Wait()
	if old[LaneAPI] != first {
		t.Fatal("registration changed an earlier snapshot")
	}
}

func TestJobStoreSnapshots(t *testing.T) {
	fixture := func() *Job {
		return &Job{ID: "job", Status: "queued", RetryOptions: []Target{{Model: "original"}}, Task: &Task{Ask: "internal", RefImages: []string{"ref"}, Tools: []byte("[]"), ToolChoice: []byte("{}"), Messages: []Message{{Content: "msg", Images: []string{"img"}, ToolCalls: []byte("[]")}}}}
	}
	mutate := func(j *Job) {
		j.Status = "changed"
		j.RetryOptions[0].Model = "changed"
		j.Task.Ask = "changed"
		j.Task.RefImages[0] = "changed"
		j.Task.Tools[0] = '!'
		j.Task.ToolChoice[0] = '!'
		m := &j.Task.Messages[0]
		m.Content = "changed"
		m.Images[0] = "changed"
		m.ToolCalls[0] = '!'
	}
	s := NewJobStore(nil, mutate)
	input := fixture()
	if err := s.Put(input); err != nil {
		t.Fatal(err)
	}
	mutate(input)
	previous, _ := s.Get("job")
	list := s.List("")
	want := fixture()
	want.CreatedAt = previous.CreatedAt
	want.UpdatedAt = previous.UpdatedAt
	// 在下一次 Update 替换表内版本之前，分别验证 Get 和 List 的调用方不能写回当前版本。
	fromGet, _ := s.Get("job")
	mutate(fromGet)
	if current, _ := s.Get("job"); !reflect.DeepEqual(current, want) {
		t.Fatal("mutating a Get snapshot changed the current job")
	}
	mutate(s.List("")[0])
	if current, _ := s.Get("job"); !reflect.DeepEqual(current, want) {
		t.Fatal("mutating a List snapshot changed the current job")
	}
	var draft *Job
	updated, err := s.Update("job", func(j *Job) { draft = j; j.Status = "done"; j.Task.RefImages[0] = "new" })
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range []*Job{previous, list[0]} {
		if !reflect.DeepEqual(j, want) {
			t.Fatal("previous snapshot changed")
		}
		mutate(j)
	}
	want.Status = "done"
	want.Task.RefImages[0] = "new"
	want.UpdatedAt = updated.UpdatedAt
	if !reflect.DeepEqual(updated, want) {
		t.Fatal("callback changed Update result")
	}
	mutate(updated)
	mutate(draft)
	current, _ := s.Get("job")
	if !reflect.DeepEqual(current, want) {
		t.Fatal("caller modified stored job")
	}
}
