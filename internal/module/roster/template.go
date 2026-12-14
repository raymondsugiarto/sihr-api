package roster

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/yourorg/hr-api/internal/apperror"
	"github.com/yourorg/hr-api/internal/civil"
	"github.com/yourorg/hr-api/internal/pagination"
)

// ListTemplates returns a page of roster templates.
func (s *Service) ListTemplates(ctx context.Context, in ListTemplatesInput) (pagination.ListOutput[TemplateOutput], error) {
	in.Normalize()
	rows, total, err := s.repo.ListTemplates(ctx, in.Offset(), in.PageSize)
	if err != nil {
		return pagination.ListOutput[TemplateOutput]{}, err
	}
	items := make([]TemplateOutput, 0, len(rows))
	for _, t := range rows {
		_, days, err := s.repo.GetTemplate(ctx, t.ID)
		if err != nil {
			return pagination.ListOutput[TemplateOutput]{}, err
		}
		items = append(items, toTemplateOutput(t, days))
	}
	return pagination.NewList(items, in.Input, total), nil
}

// GetTemplate returns one template.
func (s *Service) GetTemplate(ctx context.Context, id string) (TemplateOutput, error) {
	t, days, err := s.repo.GetTemplate(ctx, id)
	if err != nil {
		return TemplateOutput{}, notFound(err, "roster template")
	}
	return toTemplateOutput(t, days), nil
}

// CreateTemplate adds a recurring pattern.
func (s *Service) CreateTemplate(ctx context.Context, in CreateTemplateInput) (TemplateOutput, error) {
	now := s.now().UTC()
	t := Template{ID: uuid.NewString(), Name: strings.TrimSpace(in.Name), Description: in.Description, CycleDays: in.CycleDays, CreatedAt: now, UpdatedAt: now}
	days, err := s.templateDays(ctx, t.ID, in)
	if err != nil {
		return TemplateOutput{}, err
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error { return s.repo.CreateTemplate(ctx, t, days) })
	if err != nil {
		return TemplateOutput{}, err
	}
	_ = s.audit.Record(ctx, tableTemplate, t.ID, "create", map[string]any{"name": t.Name, "cycleDays": t.CycleDays})
	return toTemplateOutput(t, days), nil
}

// UpdateTemplate replaces a template and its days.
func (s *Service) UpdateTemplate(ctx context.Context, id string, in UpdateTemplateInput) (TemplateOutput, error) {
	t, _, err := s.repo.GetTemplate(ctx, id)
	if err != nil {
		return TemplateOutput{}, notFound(err, "roster template")
	}
	now := s.now().UTC()
	t.Name, t.Description, t.CycleDays, t.UpdatedAt = strings.TrimSpace(in.Name), in.Description, in.CycleDays, now
	days, err := s.templateDays(ctx, t.ID, in)
	if err != nil {
		return TemplateOutput{}, err
	}
	err = s.tx.InTx(ctx, func(ctx context.Context) error { return s.repo.UpdateTemplate(ctx, t, days, now) })
	if err != nil {
		return TemplateOutput{}, notFound(err, "roster template")
	}
	_ = s.audit.Record(ctx, tableTemplate, t.ID, "update", map[string]any{"name": t.Name, "cycleDays": t.CycleDays})
	return toTemplateOutput(t, days), nil
}

func (s *Service) templateDays(ctx context.Context, templateID string, in CreateTemplateInput) ([]TemplateDay, error) {
	seen := map[int]bool{}
	var shiftIDs []string
	now := s.now().UTC()
	days := make([]TemplateDay, 0, len(in.Days))
	for _, d := range in.Days {
		if d.DayIndex >= in.CycleDays {
			return nil, apperror.Field("days", "dayIndex must be less than cycleDays")
		}
		if seen[d.DayIndex] {
			return nil, apperror.Field("days", "each dayIndex may appear only once")
		}
		seen[d.DayIndex] = true
		sid := shiftFor(d.Type, d.ShiftID)
		if sid != "" {
			shiftIDs = append(shiftIDs, sid)
		}
		days = append(days, TemplateDay{ID: uuid.NewString(), RosterTemplateID: templateID, DayIndex: d.DayIndex,
			AssignmentType: d.Type, ShiftID: ptrOf(sid), CreatedAt: now, UpdatedAt: now})
	}
	shifts, err := s.repo.ShiftsByIDs(ctx, shiftIDs)
	if err != nil {
		return nil, err
	}
	for _, id := range shiftIDs {
		if _, ok := shifts[id]; !ok {
			return nil, apperror.Field("days", "shift "+id+" not found")
		}
	}
	return days, nil
}

// DeleteTemplate soft-deletes a template (assignments already generated stay).
func (s *Service) DeleteTemplate(ctx context.Context, id string) error {
	if _, _, err := s.repo.GetTemplate(ctx, id); err != nil {
		return notFound(err, "roster template")
	}
	if err := s.repo.DeleteTemplate(ctx, id, s.now().UTC()); err != nil {
		return notFound(err, "roster template")
	}
	_ = s.audit.Record(ctx, tableTemplate, id, "delete", nil)
	return nil
}

// ApplyTemplate generates draft assignments from a template for employees over a date range.
func (s *Service) ApplyTemplate(ctx context.Context, id string, in ApplyTemplateInput) (ChangeOutput, error) {
	t, days, err := s.repo.GetTemplate(ctx, id)
	if err != nil {
		return ChangeOutput{}, notFound(err, "roster template")
	}
	from, to, err := parseRange(in.StartDate, in.EndDate)
	if err != nil {
		return ChangeOutput{}, err
	}
	anchor := from
	if in.AnchorDate != "" {
		anchor, _ = civil.ParseDate(in.AnchorDate)
	}
	want := expand(t.CycleDays, days, anchor, from, to, in.EmployeeIDs)
	if len(want) == 0 {
		return ChangeOutput{Items: []AssignmentOutput{}, Warnings: []WarningOutput{}}, nil
	}
	return s.apply(ctx, want, in.Overwrite, SourceTemplate)
}

// CycleIndex is the template day index of date d when day 0 falls on anchor.
func CycleIndex(cycle int, anchor, d civil.Date) int {
	i := anchor.DaysUntil(d) % cycle
	if i < 0 {
		i += cycle
	}
	return i
}

// expand turns a template into desired employee-days.
func expand(cycle int, days []TemplateDay, anchor, from, to civil.Date, employeeIDs []string) []desired {
	byIdx := map[int]TemplateDay{}
	for _, d := range days {
		byIdx[d.DayIndex] = d
	}
	var want []desired
	for _, d := range civil.Range(from, to) {
		td, ok := byIdx[CycleIndex(cycle, anchor, d)]
		if !ok {
			continue
		}
		for _, e := range employeeIDs {
			want = append(want, desired{EmployeeID: e, Date: d, Type: td.AssignmentType, ShiftID: strOf(td.ShiftID)})
		}
	}
	return want
}
