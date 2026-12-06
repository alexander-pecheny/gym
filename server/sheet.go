package gymserver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"sync"
	"time"

	"code.pecheny.me/pecheny/gym/domain/plan"
)

// The plans live in the coach's Google sheet, which the coach keeps editing,
// so gym reads it rather than copying it: the tab's CSV export (GYM_SHEET_CSV),
// checked in the background every sheetEvery. A check that finds the export
// byte for byte as it was changes nothing; a different one is parsed and
// replaces the plan. Pages only read what the last check left, so a page
// never waits on Google. The last good export is kept on disk
// (GYM_SHEET_CACHE): it is what a restart shows until its first check, and
// what a Google outage leaves on screen, with a note.

const (
	sheetEvery    = 30 * time.Minute
	sheetTimeout  = 15 * time.Second
	sheetMaxBytes = 8 << 20
)

type sheetSource struct {
	url, cachePath string
	client         *http.Client

	mu   sync.Mutex
	view sheetView
	have bool
	last []byte // the export the view was parsed from
	err  error  // why there is no view yet
}

// sheetView is what a page draws from: the Sessions, and whether they are the
// sheet as it is now or a copy from AsOf, when it was last read.
type sheetView struct {
	Sessions []plan.Session
	Stale    bool
	AsOf     time.Time
}

func newSheetSource(url, cachePath string) *sheetSource {
	s := &sheetSource{url: url, cachePath: cachePath, client: &http.Client{Timeout: sheetTimeout}}
	if body, asOf, err := s.readCache(); err == nil {
		if sessions, err := plan.ParseCSV(bytes.NewReader(body)); err == nil {
			s.view, s.have, s.last = sheetView{Sessions: sessions, AsOf: asOf}, true, body
		}
	}
	s.err = errors.New("the sheet has not been read yet")
	return s
}

// Sessions is the plan as the last check left it.
func (s *sheetSource) Sessions(context.Context) (sheetView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.have {
		return sheetView{}, s.err
	}
	return s.view, nil
}

// Run checks the sheet now and then every sheetEvery until ctx ends.
func (s *sheetSource) Run(ctx context.Context) {
	t := time.NewTicker(sheetEvery)
	defer t.Stop()
	for {
		if err := s.Check(ctx); err != nil {
			log.Printf("sheet: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Check reads the export once and takes it if it differs from the last one.
// A failed read keeps the plan it had and marks it stale.
func (s *sheetSource) Check(ctx context.Context) error {
	body, err := s.fetch(ctx)
	var sessions []plan.Session
	if err == nil && !s.same(body) {
		sessions, err = plan.ParseCSV(bytes.NewReader(body))
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case err != nil:
		s.view.Stale = true
		if !s.have {
			s.err = err
		}
		return err
	case sessions == nil && s.have && bytes.Equal(body, s.last):
		s.view.Stale, s.view.AsOf = false, now
		return nil
	}
	s.view, s.have, s.last = sheetView{Sessions: sessions, AsOf: now}, true, body
	s.keep(body)
	log.Printf("sheet: changed, %d sessions", len(sessions))
	return nil
}

func (s *sheetSource) same(body []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.have && bytes.Equal(body, s.last)
}

func (s *sheetSource) fetch(ctx context.Context) ([]byte, error) {
	if s.url == "" {
		return nil, errors.New("GYM_SHEET_CSV is not set")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("export answered %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, sheetMaxBytes))
}

func (s *sheetSource) keep(body []byte) {
	tmp := s.cachePath + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		log.Printf("sheet: keep copy: %v", err)
		return
	}
	logDropped("sheet: keep copy", os.Rename(tmp, s.cachePath))
}

func (s *sheetSource) readCache() ([]byte, time.Time, error) {
	st, err := os.Stat(s.cachePath)
	if err != nil {
		return nil, time.Time{}, err
	}
	body, err := os.ReadFile(s.cachePath)
	return body, st.ModTime(), err
}
