// Package notesapi provides an in-memory Notes CRUD backend for the examples/notes apps.
package notesapi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

// ErrNotFound reports a missing org or note.
var ErrNotFound = errors.New("notesapi: note not found")

// Note represents a persisted note belonging to an organization.
type Note struct {
	Org     string
	ID      int
	Title   string
	Body    string
	Version int
}

// UpdateNoteRequest carries edited fields for saving an existing note.
type UpdateNoteRequest struct {
	Org   string
	ID    int
	Title string
	Body  string
}

// CreateNoteRequest carries fields for creating a new note in an organization.
type CreateNoteRequest struct {
	Org   string
	Title string
	Body  string
}

// ValidationError simulates an HTTP 422 response with per-field errors.
// It satisfies form.FieldErrors without importing the form package.
type ValidationError struct {
	Message string
	Fields  map[string]string
}

func (e ValidationError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "validation failed"
}

// FieldErrors returns field-level validation messages keyed by field name.
func (e ValidationError) FieldErrors() map[string]string {
	return e.Fields
}

// NoteKey identifies a note within an organization.
type NoteKey struct {
	Org string
	ID  int
}

// Store is a concurrency-safe in-memory Notes backend with deterministic test hooks.
type Store struct {
	mu          sync.Mutex
	notes       map[NoteKey]Note
	nextID      map[string]int
	listFetches map[string]int
	noteFetches map[NoteKey]int

	nextErr    error
	fetchGate  chan struct{}
	updateGate chan struct{}
}

// NewStore returns a Store seeded with sample notes for "acme" and "beta".
func NewStore() *Store {
	s := &Store{
		notes:       make(map[NoteKey]Note),
		nextID:      map[string]int{"acme": 3, "beta": 2},
		listFetches: make(map[string]int),
		noteFetches: make(map[NoteKey]int),
	}
	s.notes[NoteKey{Org: "acme", ID: 1}] = Note{
		Org:     "acme",
		ID:      1,
		Title:   "Architecture RFC",
		Body:    "Keep router, query, and form decoupled.",
		Version: 1,
	}
	s.notes[NoteKey{Org: "acme", ID: 2}] = Note{
		Org:     "acme",
		ID:      2,
		Title:   "Release Checklist",
		Body:    "Run race detector and WASM build.",
		Version: 1,
	}
	s.notes[NoteKey{Org: "beta", ID: 1}] = Note{
		Org:     "beta",
		ID:      1,
		Title:   "Beta Roadmap",
		Body:    "Ship Notes CRUD examples.",
		Version: 1,
	}
	return s
}

// SetNextUpdateError injects a one-shot error returned by the next UpdateNote call.
func (s *Store) SetNextUpdateError(err error) {
	s.mu.Lock()
	s.nextErr = err
	s.mu.Unlock()
}

// SetFetchGate installs a channel that GetNote waits on (or nil to unblock immediately).
func (s *Store) SetFetchGate(gate chan struct{}) {
	s.mu.Lock()
	s.fetchGate = gate
	s.mu.Unlock()
}

// SetUpdateGate installs a channel that UpdateNote waits on (or nil to unblock immediately).
func (s *Store) SetUpdateGate(gate chan struct{}) {
	s.mu.Lock()
	s.updateGate = gate
	s.mu.Unlock()
}

// SeedServerNote directly updates stored note fields to simulate an out-of-band server edit.
func (s *Store) SeedServerNote(org string, id int, title, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := NoteKey{Org: org, ID: id}
	n := s.notes[key]
	n.Org = org
	n.ID = id
	n.Title = title
	n.Body = body
	n.Version++
	s.notes[key] = n
}

// ListFetchCount returns how many times ListNotes completed for org.
func (s *Store) ListFetchCount(org string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listFetches[org]
}

// NoteFetchCount returns how many times GetNote completed for (org, id).
func (s *Store) NoteFetchCount(org string, id int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.noteFetches[NoteKey{Org: org, ID: id}]
}

// ListNotes returns all notes for org sorted by ID.
func (s *Store) ListNotes(ctx context.Context, org string) ([]Note, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listFetches[org]++
	var out []Note
	for k, n := range s.notes {
		if k.Org == org {
			out = append(out, n)
		}
	}
	slices.SortFunc(out, func(a, b Note) int { return a.ID - b.ID })
	return out, nil
}

// GetNote fetches a single note by org and ID.
func (s *Store) GetNote(ctx context.Context, key NoteKey) (Note, error) {
	s.mu.Lock()
	gate := s.fetchGate
	s.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return Note{}, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return Note{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noteFetches[key]++
	n, ok := s.notes[key]
	if !ok {
		return Note{}, fmt.Errorf("%w: %s/%d", ErrNotFound, key.Org, key.ID)
	}
	return n, nil
}

// CreateNote inserts a new note in org and returns it.
func (s *Store) CreateNote(ctx context.Context, req CreateNoteRequest) (Note, error) {
	if err := ctx.Err(); err != nil {
		return Note{}, err
	}
	title := strings.TrimSpace(req.Title)
	body := strings.TrimSpace(req.Body)
	if errs := validateServerFields(title, body); len(errs) > 0 {
		return Note{}, ValidationError{Message: "422 Unprocessable Entity", Fields: errs}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextID[req.Org]
	if id == 0 {
		id = 1
	}
	s.nextID[req.Org] = id + 1
	n := Note{
		Org:     req.Org,
		ID:      id,
		Title:   title,
		Body:    body,
		Version: 1,
	}
	s.notes[NoteKey{Org: req.Org, ID: id}] = n
	return n, nil
}

// UpdateNote updates an existing note or returns an injected error / 422 ValidationError.
func (s *Store) UpdateNote(ctx context.Context, req UpdateNoteRequest) (Note, error) {
	s.mu.Lock()
	gate := s.updateGate
	s.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return Note{}, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return Note{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.nextErr != nil {
		err := s.nextErr
		s.nextErr = nil
		return Note{}, err
	}
	key := NoteKey{Org: req.Org, ID: req.ID}
	cur, ok := s.notes[key]
	if !ok {
		return Note{}, fmt.Errorf("%w: %s/%d", ErrNotFound, req.Org, req.ID)
	}
	title := strings.TrimSpace(req.Title)
	body := strings.TrimSpace(req.Body)
	if errs := validateServerFields(title, body); len(errs) > 0 {
		return Note{}, ValidationError{Message: "422 Unprocessable Entity", Fields: errs}
	}
	cur.Title = title
	cur.Body = body
	cur.Version++
	s.notes[key] = cur
	return cur, nil
}

// DeleteNote deletes a note from org.
func (s *Store) DeleteNote(ctx context.Context, key NoteKey) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.notes[key]; !ok {
		return fmt.Errorf("%w: %s/%d", ErrNotFound, key.Org, key.ID)
	}
	delete(s.notes, key)
	return nil
}

func validateServerFields(title, body string) map[string]string {
	errs := make(map[string]string)
	if strings.EqualFold(title, "reserved") {
		errs["title"] = "title is reserved in this organization"
	}
	if strings.EqualFold(title, "strict") && len(body) < 12 {
		errs["title"] = "strict title requires a longer body"
		errs["body"] = "body must be at least 12 characters when title is strict"
	}
	if len(errs) == 0 {
		return nil
	}
	return errs
}
