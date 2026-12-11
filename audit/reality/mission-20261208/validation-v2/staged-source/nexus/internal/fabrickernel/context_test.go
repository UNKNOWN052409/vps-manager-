package fabrickernel

import "testing"

func TestContextStorePutListGet(t *testing.T) {
	s := NewContextStore(10)
	ctx := s.Put(ExecutionContext{ID: "ctx1", Intent: "run job", Priority: 5, Constraints: map[string]interface{}{"gpu": true}})
	if ctx.ID != "ctx1" || ctx.CreatedAt.IsZero() || ctx.UpdatedAt.IsZero() {
		t.Fatalf("bad ctx=%+v", ctx)
	}
	got, ok := s.Get("ctx1")
	if !ok || got.Intent != "run job" {
		t.Fatalf("missing ctx: %+v %v", got, ok)
	}
	list := s.List(5)
	if len(list) != 1 || list[0].ID != "ctx1" {
		t.Fatalf("bad list=%+v", list)
	}
}

func TestContextStoreAnnotate(t *testing.T) {
	s := NewContextStore(10)
	s.Put(ExecutionContext{ID: "ctx1", Intent: "run job"})
	ctx, ok := s.Annotate("ctx1", map[string]interface{}{"selected_cell": "n1"})
	if !ok {
		t.Fatal("annotate failed")
	}
	if ctx.Annotations["selected_cell"] != "n1" {
		t.Fatalf("bad annotations=%+v", ctx.Annotations)
	}
}

func TestContextStorePrunesOldest(t *testing.T) {
	s := NewContextStore(2)
	s.Put(ExecutionContext{ID: "a"})
	s.Put(ExecutionContext{ID: "b"})
	s.Put(ExecutionContext{ID: "c"})
	if s.Count() != 2 {
		t.Fatalf("count=%d", s.Count())
	}
	if _, ok := s.Get("a"); ok {
		t.Fatal("oldest context should be pruned")
	}
}
