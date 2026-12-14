package civil

import (
	"encoding/json"
	"testing"
	"time"
)

func TestDateArithmetic(t *testing.T) {
	t.Parallel()
	d := MustDate("2026-12-31")
	if got := d.AddDays(1).String(); got != "2027-01-01" {
		t.Fatalf("AddDays = %s", got)
	}
	if got := MustDate("2026-11-30").WeekStart().String(); got != "2026-11-30" { // Monday
		t.Fatalf("WeekStart(Mon) = %s", got)
	}
	if got := MustDate("2026-12-06").WeekStart().String(); got != "2026-11-30" { // Sunday
		t.Fatalf("WeekStart(Sun) = %s", got)
	}
	if MustDate("2026-12-06").ISOWeekday() != 7 {
		t.Fatal("Sunday must be ISO weekday 7")
	}
	if n := MustDate("2026-11-01").DaysUntil(MustDate("2026-11-30")); n != 29 {
		t.Fatalf("DaysUntil = %d", n)
	}
	if len(Range(MustDate("2026-02-27"), MustDate("2026-03-02"))) != 4 {
		t.Fatal("Range must be inclusive")
	}
}

func TestDateAtUsesLocation(t *testing.T) {
	t.Parallel()
	jkt, _ := time.LoadLocation("Asia/Jakarta") // UTC+7, no DST
	got := MustDate("2026-11-30").At(MustTime("08:00"), jkt)
	want := time.Date(2026, 11, 30, 1, 0, 0, 0, time.UTC)
	if !got.Equal(want) || got.Location() != time.UTC {
		t.Fatalf("At = %v, want %v (UTC)", got, want)
	}
	// 23:30 UTC on the 29th is already the 30th in Jakarta.
	if d := DateIn(time.Date(2026, 11, 29, 23, 30, 0, 0, time.UTC), jkt); d.String() != "2026-11-30" {
		t.Fatalf("DateIn = %s", d)
	}
}

func TestDateJSONAndScan(t *testing.T) {
	t.Parallel()
	b, _ := json.Marshal(struct{ D Date }{MustDate("2026-01-02")})
	if string(b) != `{"D":"2026-01-02"}` {
		t.Fatalf("marshal = %s", b)
	}
	b, _ = json.Marshal(struct{ D Date }{})
	if string(b) != `{"D":null}` {
		t.Fatalf("zero marshal = %s", b)
	}
	var d Date
	if err := d.Scan(time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)); err != nil || d.String() != "2026-03-04" {
		t.Fatalf("scan time = %v %v", d, err)
	}
	if err := d.Scan("2026-05-06T00:00:00Z"); err != nil || d.String() != "2026-05-06" {
		t.Fatalf("scan string = %v %v", d, err)
	}
	if v, _ := (Date{}).Value(); v != nil {
		t.Fatal("zero date must store NULL")
	}
}
