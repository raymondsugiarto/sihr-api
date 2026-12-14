package attendance

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yourorg/hr-api/internal/storage"
	"github.com/yourorg/hr-api/internal/tenancy"
)

type memFiles struct{ objs map[string][]byte }

func (m *memFiles) Put(_ context.Context, key string, r io.Reader, _ string) error {
	b, _ := io.ReadAll(r)
	m.objs[key] = b
	return nil
}

func (m *memFiles) Open(_ context.Context, key string) (io.ReadCloser, error) {
	b, ok := m.objs[key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

var pngBytes = append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 32)...)

func photo(b []byte) Upload { return Upload{FileName: "me.png", Body: bytes.NewReader(b)} }

func clockedIn(t *testing.T, now time.Time) (*Service, *memFiles, string) {
	t.Helper()
	svc, _ := newSvc(now)
	files := &memFiles{objs: map[string][]byte{}}
	svc.files = files
	out, err := svc.ClockIn(as("emp", tenancy.RoleEmployee), ClockInput{Latitude: f64(-6.2002), Longitude: f64(106.8), AccuracyMeters: 15})
	if err != nil {
		t.Fatal(err)
	}
	return svc, files, out.ID
}

func TestAttachPhotoStoresOnceAndVisibleToTheManager(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	svc, files, id := clockedIn(t, now)
	emp := as("emp", tenancy.RoleEmployee)

	out, err := svc.AttachPhoto(emp, id, photo(pngBytes))
	if err != nil || !out.HasPhoto {
		t.Fatalf("attach = %+v, %v", out, err)
	}
	if len(files.objs) != 1 {
		t.Fatalf("stored objects = %d", len(files.objs))
	}
	for key := range files.objs {
		if !strings.HasPrefix(key, "tenants/t1/employees/emp/attendance/"+id) || !strings.HasSuffix(key, ".png") {
			t.Fatalf("key = %q", key)
		}
	}
	if _, err := svc.AttachPhoto(emp, id, photo(pngBytes)); httpStatus(err) != http.StatusConflict {
		t.Fatalf("a second photo must be refused, got %v", err)
	}
	rc, ctype, err := svc.OpenPhoto(as("boss", tenancy.RoleManager), id)
	if err != nil || ctype != "image/png" {
		t.Fatalf("manager open = %q, %v", ctype, err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, pngBytes) {
		t.Fatal("stored bytes differ")
	}
	if _, _, err := svc.OpenPhoto(as("peer", tenancy.RoleManager), id); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("someone else's manager must not see it, got %v", err)
	}
}

func TestAttachPhotoRules(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	svc, _, id := clockedIn(t, now)
	emp := as("emp", tenancy.RoleEmployee)

	if _, err := svc.AttachPhoto(emp, id, photo([]byte("<?php echo 1;"))); httpStatus(err) != http.StatusUnprocessableEntity {
		t.Fatalf("a non-image must be refused even if called .png, got %v", err)
	}
	svc.maxPhotoBytes = 16
	if _, err := svc.AttachPhoto(emp, id, photo(pngBytes)); httpStatus(err) != http.StatusUnprocessableEntity {
		t.Fatalf("an oversized photo must be refused, got %v", err)
	}
	svc.maxPhotoBytes = 0
	if _, err := svc.AttachPhoto(as("boss", tenancy.RoleManager), id, photo(pngBytes)); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("only the employee may attach, got %v", err)
	}
	if _, err := svc.AttachPhoto(as("hr", tenancy.RoleHR), id, photo(pngBytes)); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("HR may not attach either, got %v", err)
	}
	if _, _, err := svc.OpenPhoto(emp, id); httpStatus(err) != http.StatusNotFound {
		t.Fatalf("no photo yet, got %v", err)
	}
	svc.WithClock(func() time.Time { return now.Add(25 * time.Hour) })
	if _, err := svc.AttachPhoto(emp, id, photo(pngBytes)); httpStatus(err) != http.StatusConflict {
		t.Fatalf("after 24h a photo cannot be added, got %v", err)
	}
}
