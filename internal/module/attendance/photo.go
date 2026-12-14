package attendance

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"time"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/authn"
	"github.com/yourorg/hr-api/internal/database"
	"github.com/yourorg/hr-api/internal/storage"
	"github.com/yourorg/hr-api/internal/tenancy"
)

// Proof photo of a clock event (FR-3.x, optional). The employee attaches it right after clocking in
// or out: only the person who clocked may add it, once, within photoWindow, so a photo cannot be
// swapped in later as evidence. Managers, HR and admin read it with the same visibility as the event.
const (
	photoWindow          = 24 * time.Hour
	defaultMaxPhotoBytes = 5 << 20
)

// photoTypes maps the sniffed content type to the stored file extension. The type is taken from the
// bytes, not from what the client says.
var photoTypes = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}

// Upload is a photo received by the handler.
type Upload struct {
	FileName string
	Body     io.Reader
}

// AttachPhoto stores the proof photo of one of the caller's own events.
func (s *Service) AttachPhoto(ctx context.Context, eventID string, f Upload) (EventOutput, error) {
	p, err := authn.MustPrincipal(ctx)
	if err != nil {
		return EventOutput{}, err
	}
	if s.files == nil {
		return EventOutput{}, apperror.Conflict("photo storage is not configured")
	}
	e, err := s.repo.GetEvent(ctx, eventID)
	if errors.Is(err, database.ErrNotFound) {
		return EventOutput{}, apperror.NotFound("attendance event not found")
	}
	if err != nil {
		return EventOutput{}, err
	}
	if p.EmployeeID == "" || p.EmployeeID != e.EmployeeID {
		// Same answer as for an unknown event: do not reveal other people's events.
		return EventOutput{}, apperror.NotFound("attendance event not found")
	}
	now := s.now().UTC()
	if e.PhotoKey != "" {
		return EventOutput{}, apperror.Conflict("this event already has a photo")
	}
	if now.Sub(e.ServerReceivedAt) > photoWindow {
		return EventOutput{}, apperror.Conflict("a photo can only be added within 24 hours of the clock event")
	}
	limit := s.maxPhotoBytes
	if limit <= 0 {
		limit = defaultMaxPhotoBytes
	}
	data, err := io.ReadAll(io.LimitReader(f.Body, limit+1))
	if err != nil {
		return EventOutput{}, apperror.Field("file", "cannot be read")
	}
	if int64(len(data)) > limit {
		return EventOutput{}, apperror.Field("file", fmt.Sprintf("file is larger than %d bytes", limit))
	}
	ctype := http.DetectContentType(data)
	ext, ok := photoTypes[ctype]
	if !ok {
		return EventOutput{}, apperror.Field("file", "the photo must be a JPEG, PNG or WebP image")
	}
	tid, err := tenancy.TenantID(ctx)
	if err != nil {
		return EventOutput{}, err
	}
	key := path.Join("tenants", tid, "employees", e.EmployeeID, "attendance", e.ID+ext)
	if err := s.files.Put(ctx, key, bytes.NewReader(data), ctype); err != nil {
		return EventOutput{}, err
	}
	e.PhotoKey, e.UpdatedAt = key, now
	if err := s.repo.UpdateEvent(ctx, e); err != nil {
		return EventOutput{}, err
	}
	_ = s.audit.Record(ctx, tableEvent, e.ID, "attach_photo", map[string]any{"employeeId": e.EmployeeID, "bytes": len(data), "type": ctype})
	return s.GetEvent(ctx, e.ID)
}

// OpenPhoto returns the proof photo and its content type when the caller may see the event.
func (s *Service) OpenPhoto(ctx context.Context, eventID string) (io.ReadCloser, string, error) {
	if _, err := s.GetEvent(ctx, eventID); err != nil { // visibility rules live in GetEvent
		return nil, "", err
	}
	e, err := s.repo.GetEvent(ctx, eventID)
	if err != nil {
		return nil, "", err
	}
	if e.PhotoKey == "" || s.files == nil {
		return nil, "", apperror.NotFound("this event has no photo")
	}
	rc, err := s.files.Open(ctx, e.PhotoKey)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, "", apperror.NotFound("photo not found")
	}
	if err != nil {
		return nil, "", err
	}
	ctype := "application/octet-stream"
	for t, ext := range photoTypes {
		if path.Ext(e.PhotoKey) == ext {
			ctype = t
		}
	}
	return rc, ctype, nil
}
