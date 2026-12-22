package domain

import (
	"errors"
	"fmt"
	"testing"
)

// Python also reads some dates in digits of other scripts.
func TestNormalizeDateAcceptsOnlyASCIIDigits(t *testing.T) {
	text := "２０２６年1月2日"
	if got, err := NormalizeDate(text); err == nil {
		t.Errorf("NormalizeDate(%q) = %s, want an error", text, *got)
	} else if want := "Invalid date value: " + text; err.Error() != want {
		t.Errorf("NormalizeDate(%q) fails with %q, want %q", text, err, want)
	}
}

func TestBuildSourceKeyDependsOnEveryIdentityField(t *testing.T) {
	date, otherDate := "2026-01-02", "2026-02-02"
	base := ImportRecord{
		ActorRaw: " Actor ", DeliveryDate: &date, Title: "Title", EntryDate: &date, UploadTitle: "Upload", SourceName: "Source",
	}
	key := func(change func(*ImportRecord)) string {
		record := base
		change(&record)
		return BuildSourceKey(&record)
	}
	want := key(func(*ImportRecord) {})
	for name, change := range map[string]func(*ImportRecord){
		"actor":         func(r *ImportRecord) { r.ActorRaw = "Changed" },
		"delivery date": func(r *ImportRecord) { r.DeliveryDate = &otherDate },
		"title":         func(r *ImportRecord) { r.Title = "Changed" },
		"entry date":    func(r *ImportRecord) { r.EntryDate = nil },
		"upload title":  func(r *ImportRecord) { r.UploadTitle = "Changed" },
		"source":        func(r *ImportRecord) { r.SourceName = "" },
	} {
		if key(change) == want {
			t.Errorf("changing the %s keeps the source key", name)
		}
	}
	for name, change := range map[string]func(*ImportRecord){
		"letter case and space": func(r *ImportRecord) { r.ActorRaw = "ACTOR" },
		"note":                  func(r *ImportRecord) { r.Note = &date },
		"links":                 func(r *ImportRecord) { r.Links = []LinkItem{{LinkOrder: 1}} },
	} {
		if key(change) != want {
			t.Errorf("changing the %s changes the source key", name)
		}
	}
}

func TestIsUserError(t *testing.T) {
	for _, err := range []error{
		&ConfigError{}, &ValidationError{}, &NotFoundError{}, &ExternalToolError{}, &ImportRowError{},
	} {
		if !IsUserError(fmt.Errorf("wrapped: %w", err)) {
			t.Errorf("%T is not a user error", err)
		}
	}
	if IsUserError(errors.New("fault")) {
		t.Error("a plain error is a user error")
	}
	cause := errors.New("cause")
	if err := (&ConfigError{Message: "message", Err: cause}); !errors.Is(err, cause) || err.Error() != "message" {
		t.Error("ConfigError hides its cause or reports it in its message")
	}
}
