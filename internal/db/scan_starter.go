package db

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"fmt"
)

// What kind of starter a scan has. Only the first three are stored; the others
// describe a scan by its source.
const (
	StarterUser     = "user"
	StarterAPIKey   = "api_key"
	StarterSchedule = "schedule"
	StarterFollowUp = "follow_up"
	StarterRemote   = "remote"
)

// Starter is who or what started a scan. ID tells two starters of a kind with
// the same name apart; the API never shows it.
type Starter struct {
	Kind string `json:"kind"`
	ID   string `json:"id,omitempty"`
	Name string `json:"name,omitempty"`
}

type starterKey struct{}

// WithStarter makes every scan created with the context record starter.
func WithStarter(ctx context.Context, starter *Starter) context.Context {
	return context.WithValue(ctx, starterKey{}, starter)
}

// StarterFrom returns the starter of scans created with ctx; nil if unknown.
func StarterFrom(ctx context.Context) *Starter {
	starter, _ := ctx.Value(starterKey{}).(*Starter)
	return starter
}

// Value stores the starter as JSON, and nil as NULL.
func (s *Starter) Value() (driver.Value, error) {
	if s == nil {
		return nil, nil
	}
	b, err := json.Marshal(s)
	if err != nil {
		return nil, fmt.Errorf("encode scan starter: %w", err)
	}
	return string(b), nil
}

// Scan reads what Value stored.
func (s *Starter) Scan(src any) error {
	var stored []byte
	switch v := src.(type) {
	case []byte:
		stored = v
	case string:
		stored = []byte(v)
	default:
		return fmt.Errorf("read scan starter: unexpected %T", src)
	}
	if err := json.Unmarshal(stored, s); err != nil {
		return fmt.Errorf("decode scan starter: %w", err)
	}
	return nil
}

// starterOf returns the stored starter. Without one, the scan's source says
// what is known about it; nil when that is nothing.
func starterOf(stored *Starter, source *string) *Starter {
	if stored != nil || source == nil {
		return stored
	}
	switch *source {
	case ScanSourceAuto:
		return &Starter{Kind: StarterFollowUp}
	case ScanSourceScheduled:
		return &Starter{Kind: StarterSchedule}
	case ScanSourceRemote:
		return &Starter{Kind: StarterRemote}
	}
	return nil
}
