package storage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var storage38Broken = errors.New("storage38 reader failed")

type storage38Reader struct {
	cancel context.CancelFunc
	fail   bool
	done   bool
}

func (r *storage38Reader) Read(p []byte) (int, error) {
	if r.done {
		if r.fail {
			return 0, storage38Broken
		}
		return 0, io.EOF
	}
	r.done = true
	n := copy(p, "new")
	if r.cancel != nil {
		r.cancel()
	}
	return n, nil
}
func TestStorage38AtomicWrites(t *testing.T) {
	for _, name := range []string{"reader_failure_preserves_existing", "midstream_cancel_preserves_existing", "reader_failure_leaves_no_new_object", "success_replaces"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			b := NewLocalBackend(root)
			key := "object"
			old := []byte("original")
			exists := name != "reader_failure_leaves_no_new_object"
			if exists {
				if err := b.Put(context.Background(), key, old); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			r := &storage38Reader{fail: strings.HasPrefix(name, "reader_failure")}
			if strings.HasPrefix(name, "midstream") {
				r.cancel = cancel
			}
			var reader io.Reader = r
			if name == "success_replaces" {
				reader = bytes.NewBufferString("replacement")
			}
			err := b.PutStream(ctx, key, reader)
			got, readErr := os.ReadFile(filepath.Join(root, key))
			if name == "success_replaces" {
				if err != nil || readErr != nil || string(got) != "replacement" {
					t.Fatalf("successful write %q %v %v", got, err, readErr)
				}
			} else {
				if err == nil {
					t.Error("false write ACK")
				}
				if exists && (readErr != nil || !bytes.Equal(got, old)) {
					t.Errorf("failed write damaged old object: %q %v", got, readErr)
				}
				if !exists && !os.IsNotExist(readErr) {
					t.Errorf("failed write published new object: %q %v", got, readErr)
				}
			}
			entries, e := os.ReadDir(root)
			if e != nil {
				t.Fatal(e)
			}
			want := 0
			if exists {
				want = 1
			}
			if len(entries) != want {
				t.Errorf("temporary files leaked: %v", entries)
			}
		})
	}
}
func TestStorage38Cancellation(t *testing.T) {
	for _, op := range []string{"get", "get_stream", "put", "put_stream", "delete", "exists", "list"} {
		t.Run(op, func(t *testing.T) {
			root := t.TempDir()
			b := NewLocalBackend(root)
			os.WriteFile(filepath.Join(root, "object"), []byte("original"), 0600)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			var err error
			switch op {
			case "get":
				_, err = b.Get(ctx, "object")
			case "get_stream":
				var r io.ReadCloser
				r, err = b.GetStream(ctx, "object")
				if r != nil {
					r.Close()
				}
			case "put":
				err = b.Put(ctx, "object", []byte("new"))
			case "put_stream":
				err = b.PutStream(ctx, "object", strings.NewReader("new"))
			case "delete":
				err = b.Delete(ctx, "object")
			case "exists":
				_, err = b.Exists(ctx, "object")
			case "list":
				_, err = b.List(ctx, ".")
			}
			if !errors.Is(err, context.Canceled) {
				t.Errorf("canceled %s acknowledged: %v", op, err)
			}
			got, e := os.ReadFile(filepath.Join(root, "object"))
			if e != nil || string(got) != "original" {
				t.Errorf("cancellation mutated object: %q %v", got, e)
			}
		})
	}
}
func TestStorage38Containment(t *testing.T) {
	for _, kind := range []string{"sibling_prefix", "external_symlink"} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "root")
			outside := filepath.Join(base, "root-other")
			os.Mkdir(root, 0700)
			os.Mkdir(outside, 0700)
			os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0600)
			key := "../root-other/secret"
			prefix := "../root-other"
			if kind == "external_symlink" {
				if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
					t.Fatal(err)
				}
				key = "link/secret"
				prefix = "link"
			}
			b := NewLocalBackend(root)
			for _, op := range []string{"get", "get_stream", "put", "put_stream", "delete", "exists", "list"} {
				t.Run(op, func(t *testing.T) {
					ctx := context.Background()
					var err error
					switch op {
					case "get":
						_, err = b.Get(ctx, key)
					case "get_stream":
						var r io.ReadCloser
						r, err = b.GetStream(ctx, key)
						if r != nil {
							r.Close()
						}
					case "put":
						err = b.Put(ctx, key, []byte("forged"))
					case "put_stream":
						err = b.PutStream(ctx, key, strings.NewReader("forged"))
					case "delete":
						err = b.Delete(ctx, key)
					case "exists":
						_, err = b.Exists(ctx, key)
					case "list":
						_, err = b.List(ctx, prefix)
					}
					if err == nil {
						t.Error("escaped storage root without error")
					}
					got, e := os.ReadFile(filepath.Join(outside, "secret"))
					if e != nil || string(got) != "secret" {
						t.Errorf("outside object changed: %q %v", got, e)
						os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0600)
					}
				})
			}
		})
	}
}
func TestStorage38StreamCancellation(t *testing.T) {
	b := NewLocalBackend(t.TempDir())
	b.Put(context.Background(), "object", []byte("data"))
	ctx, cancel := context.WithCancel(context.Background())
	r, err := b.GetStream(ctx, "object")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cancel()
	_, err = r.Read(make([]byte, 4))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("stream ignored cancellation: %v", err)
	}
}
func TestStorage38ManagerRouting(t *testing.T) {
	t.Run("segment_boundary", func(t *testing.T) {
		m := NewManager()
		m.Mount("/data", NewLocalBackend(t.TempDir()))
		if _, _, err := m.Backend("/database/file"); err == nil {
			t.Error("mount prefix captured sibling namespace")
		}
	})
	t.Run("canonical_duplicate", func(t *testing.T) {
		m := NewManager()
		b := NewLocalBackend(t.TempDir())
		if err := m.Mount("/data/", b); err != nil {
			t.Fatal(err)
		}
		if err := m.Mount("/data", b); err == nil {
			t.Error("duplicate normalized mount accepted")
		}
	})
	t.Run("nil_backend", func(t *testing.T) {
		defer func() {
			if r := recover(); r != nil {
				t.Errorf("nil backend panicked: %v", r)
			}
		}()
		if err := NewManager().Mount("data", nil); err == nil {
			t.Error("nil backend accepted")
		}
	})
	t.Run("relative_route_control", func(t *testing.T) {
		m := NewManager()
		b := NewLocalBackend(t.TempDir())
		m.Mount("data", b)
		if err := m.Put(context.Background(), "data/sub/file", []byte("ok")); err != nil {
			t.Fatal(err)
		}
		got, err := m.Get(context.Background(), "data/sub/file")
		if err != nil || string(got) != "ok" {
			t.Fatalf("relative route %q %v", got, err)
		}
	})
}
