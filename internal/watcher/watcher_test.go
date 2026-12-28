package watcher

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/events"

	"github.com/sebastianfs82/databasewatcher/internal/reconciler"
)

// fakes ------------------------------------------------------------------

type fakeDocker struct {
	containers []container.Summary
	inspectFn  func(id string) (container.InspectResponse, error)
	eventsCh   chan events.Message
	errCh      chan error
}

func newFakeDocker() *fakeDocker {
	return &fakeDocker{
		eventsCh: make(chan events.Message),
		errCh:    make(chan error),
	}
}

func (f *fakeDocker) ContainerList(_ context.Context, _ container.ListOptions) ([]container.Summary, error) {
	return f.containers, nil
}

func (f *fakeDocker) ContainerInspect(_ context.Context, id string) (container.InspectResponse, error) {
	if f.inspectFn != nil {
		return f.inspectFn(id)
	}
	return container.InspectResponse{
		ContainerJSONBase: &container.ContainerJSONBase{
			ID:   id,
			Name: "/" + id,
		},
		Config: &container.Config{Labels: map[string]string{}},
	}, nil
}

func (f *fakeDocker) Events(_ context.Context, _ events.ListOptions) (<-chan events.Message, <-chan error) {
	return f.eventsCh, f.errCh
}

type fakeReconciler struct {
	reconciled      []reconciler.ContainerInfo
	removed         []string
	disabled        []string
	orphaned        [][]string
	disabledOrphans [][]string
	reconcileErr    error
	removeErr       error
}

func (f *fakeReconciler) Reconcile(c reconciler.ContainerInfo) error {
	f.reconciled = append(f.reconciled, c)
	return f.reconcileErr
}

func (f *fakeReconciler) Remove(containerID string) error {
	f.removed = append(f.removed, containerID)
	return f.removeErr
}

func (f *fakeReconciler) Disable(containerID string) error {
	f.disabled = append(f.disabled, containerID)
	return nil
}

func (f *fakeReconciler) CleanupOrphans(ids []string) error {
	f.orphaned = append(f.orphaned, ids)
	return nil
}

func (f *fakeReconciler) DisableOrphans(ids []string) error {
	f.disabledOrphans = append(f.disabledOrphans, ids)
	return nil
}

var discardLogger = slog.New(slog.NewTextHandler(noopWriter{}, nil))

type noopWriter struct{}

func (noopWriter) Write(p []byte) (int, error) { return len(p), nil }

// newTestWatcher creates a Watcher with fake dependencies.
func newTestWatcher(d dockerAPI, r reconcilerAPI, deleteOnStop bool) *Watcher {
	return &Watcher{
		docker:            d,
		reconciler:        r,
		logger:            discardLogger,
		deleteOnStop:      deleteOnStop,
		reconcileInterval: 0, // disabled in tests
	}
}

// tests ------------------------------------------------------------------

func TestHandleEvent_StartReconciles(t *testing.T) {
	d := newFakeDocker()
	r := &fakeReconciler{}
	w := newTestWatcher(d, r, true)

	d.inspectFn = func(id string) (container.InspectResponse, error) {
		return container.InspectResponse{
			ContainerJSONBase: &container.ContainerJSONBase{ID: id, Name: "/mydb"},
			Config: &container.Config{
				Labels: map[string]string{
					"databasement.enabled": "true",
					"databasement.type":    "mysql",
				},
			},
		}, nil
	}

	w.handleEvent(context.Background(), events.Message{
		Action: events.ActionStart,
		Actor:  events.Actor{ID: "abc123def456789", Attributes: map[string]string{"name": "mydb"}},
	})

	if len(r.reconciled) != 1 {
		t.Fatalf("expected 1 reconcile call, got %d", len(r.reconciled))
	}
	if r.reconciled[0].Name != "mydb" {
		t.Errorf("reconciled container name: got %q, want %q", r.reconciled[0].Name, "mydb")
	}
}

func TestHandleEvent_DieDeletesWhenEnabled(t *testing.T) {
	d := newFakeDocker()
	r := &fakeReconciler{}
	w := newTestWatcher(d, r, true)

	w.handleEvent(context.Background(), events.Message{
		Action: events.ActionDie,
		Actor:  events.Actor{ID: "abc123def456789", Attributes: map[string]string{"name": "mydb"}},
	})

	if len(r.removed) != 1 || r.removed[0] != "abc123def456789" {
		t.Errorf("expected Remove(abc123def456789), got %v", r.removed)
	}
}

func TestHandleEvent_DieDisablesWhenDeleteOnStopFalse(t *testing.T) {
	d := newFakeDocker()
	r := &fakeReconciler{}
	w := newTestWatcher(d, r, false)

	w.handleEvent(context.Background(), events.Message{
		Action: events.ActionDie,
		Actor:  events.Actor{ID: "abc123def456789", Attributes: map[string]string{"name": "mydb"}},
	})

	if len(r.removed) != 0 {
		t.Errorf("expected no Remove calls, got %v", r.removed)
	}
	if len(r.disabled) != 1 || r.disabled[0] != "abc123def456789" {
		t.Errorf("expected Disable(abc123def456789), got %v", r.disabled)
	}
}

func TestHandleEvent_StartInspectError_DoesNotReconcile(t *testing.T) {
	d := newFakeDocker()
	d.inspectFn = func(id string) (container.InspectResponse, error) {
		return container.InspectResponse{}, errors.New("daemon unavailable")
	}
	r := &fakeReconciler{}
	w := newTestWatcher(d, r, true)

	// should not panic or call Reconcile
	w.handleEvent(context.Background(), events.Message{
		Action: events.ActionStart,
		Actor:  events.Actor{ID: "abc123def456789", Attributes: map[string]string{"name": "mydb"}},
	})

	if len(r.reconciled) != 0 {
		t.Errorf("expected no reconcile calls on inspect error, got %d", len(r.reconciled))
	}
}

func TestReconcileRunning_ReconcilesSetsAndCleansOrphans(t *testing.T) {
	d := newFakeDocker()
	d.containers = []container.Summary{
		{ID: "running-id-12345", State: "running"},
	}
	d.inspectFn = func(id string) (container.InspectResponse, error) {
		return container.InspectResponse{
			ContainerJSONBase: &container.ContainerJSONBase{ID: id, Name: "/mydb"},
			Config: &container.Config{
				Labels: map[string]string{"databasement.enabled": "true"},
			},
		}, nil
	}
	r := &fakeReconciler{}
	w := newTestWatcher(d, r, true)

	if err := w.reconcileRunning(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(r.reconciled) != 1 {
		t.Errorf("expected 1 reconcile call, got %d", len(r.reconciled))
	}
	if len(r.orphaned) != 1 || len(r.orphaned[0]) != 1 || r.orphaned[0][0] != "mydb" {
		t.Errorf("unexpected orphaned call: %v", r.orphaned)
	}
}

func TestReconcileRunning_DisablesOrphansWhenDeleteOnStopFalse(t *testing.T) {
	d := newFakeDocker()
	d.containers = []container.Summary{{ID: "abc123", State: "running"}}
	d.inspectFn = func(id string) (container.InspectResponse, error) {
		return container.InspectResponse{
			ContainerJSONBase: &container.ContainerJSONBase{ID: id, Name: "/mydb"},
			Config: &container.Config{
				Labels: map[string]string{"databasement.enabled": "true"},
			},
		}, nil
	}
	r := &fakeReconciler{}
	w := newTestWatcher(d, r, false)

	if err := w.reconcileRunning(context.Background()); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(r.orphaned) != 0 {
		t.Errorf("expected no CleanupOrphans calls, got %d", len(r.orphaned))
	}
	if len(r.disabledOrphans) != 1 || len(r.disabledOrphans[0]) != 1 || r.disabledOrphans[0][0] != "mydb" {
		t.Errorf("expected 1 DisableOrphans call with 'mydb', got %v", r.disabledOrphans)
	}
}

func TestRun_CancelledContextReturns(t *testing.T) {
	d := newFakeDocker()
	r := &fakeReconciler{}
	w := newTestWatcher(d, r, true)

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel immediately

	err := w.Run(ctx)
	if err != nil && !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled or nil, got %v", err)
	}
}

func TestShortID(t *testing.T) {
	cases := []struct{ in, want string }{
		{"abc123def456789xyz", "abc123def456"},
		{"short", "short"},
		{"exactly12ch", "exactly12ch"},
	}
	for _, tc := range cases {
		if got := shortID(tc.in); got != tc.want {
			t.Errorf("shortID(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestReconcileRunning_SkipsOrphanHandlingWhenInspectFails(t *testing.T) {
	for _, deleteOnStop := range []bool{true, false} {
		d := newFakeDocker()
		d.containers = []container.Summary{{ID: "abc", State: "running"}}
		d.inspectFn = func(string) (container.InspectResponse, error) {
			return container.InspectResponse{}, errors.New("temporary failure")
		}
		r := &fakeReconciler{}
		if err := newTestWatcher(d, r, deleteOnStop).reconcileRunning(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(r.orphaned) != 0 || len(r.disabledOrphans) != 0 {
			t.Errorf("deleteOnStop=%v: orphan handling must not run with an incomplete container list", deleteOnStop)
		}
	}
}

// notFoundErr is what the Docker client treats as a "no such container" error.
type notFoundErr struct{}

func (notFoundErr) Error() string { return "No such container" }
func (notFoundErr) NotFound()     {}

func TestHandleEvent_GoneContainerIsNotLogged(t *testing.T) {
	for _, action := range []events.Action{events.ActionStart, events.ActionDie} {
		d := newFakeDocker()
		d.inspectFn = func(id string) (container.InspectResponse, error) {
			return container.InspectResponse{}, notFoundErr{}
		}
		r := &fakeReconciler{}
		w := newTestWatcher(d, r, true)
		var buf bytes.Buffer
		w.logger = slog.New(slog.NewTextHandler(&buf, nil)) // info level

		w.handleEvent(context.Background(), events.Message{
			Action: action,
			Actor:  events.Actor{ID: "abc123def456789", Attributes: map[string]string{"name": "mydb"}},
		})

		if buf.Len() != 0 {
			t.Errorf("%s: expected no log output, got %q", action, buf.String())
		}
		if len(r.reconciled) != 0 {
			t.Errorf("%s: expected no reconcile calls, got %d", action, len(r.reconciled))
		}
		// The server must still be handled by its container name.
		if action == events.ActionDie && (len(r.removed) != 1 || r.removed[0] != "mydb") {
			t.Errorf("expected mydb to be removed, got %v", r.removed)
		}
	}
}
