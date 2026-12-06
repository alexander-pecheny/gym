package gymserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

const (
	sheetA = ",1 ПОДХОД\n1 мая,ВЕС\nСИЛОВОЙ БЛОК\nЖим,10,12\n"
	sheetB = sheetA + ",1 ПОДХОД\n2 мая,ВЕС\nСИЛОВОЙ БЛОК\nТяга,20,10\n"
)

func TestCheckTakesTheSheetOnlyWhenItChanged(t *testing.T) {
	body, up := sheetA, true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !up {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		w.Write([]byte(body))
	}))
	defer srv.Close()
	cache := filepath.Join(t.TempDir(), "sheet.csv")
	s := newSheetSource(srv.URL, cache)
	ctx := context.Background()
	if _, err := s.Sessions(ctx); err == nil {
		t.Fatal("a source that never read the sheet has a plan")
	}

	if err := s.Check(ctx); err != nil {
		t.Fatal(err)
	}
	v, _ := s.Sessions(ctx)
	first := &v.Sessions[0]

	// The same export again: the parsed plan is kept as it was.
	if err := s.Check(ctx); err != nil {
		t.Fatal(err)
	}
	v, _ = s.Sessions(ctx)
	if &v.Sessions[0] != first || v.Stale {
		t.Errorf("an unchanged sheet was parsed again (stale %v)", v.Stale)
	}

	body = sheetB
	if err := s.Check(ctx); err != nil {
		t.Fatal(err)
	}
	v, _ = s.Sessions(ctx)
	if len(v.Sessions) != 2 || v.Sessions[1].Label != "2 мая" {
		t.Fatalf("the changed sheet was not taken: %+v", v.Sessions)
	}

	up = false
	if err := s.Check(ctx); err == nil {
		t.Fatal("a failed read reported no error")
	}
	v, _ = s.Sessions(ctx)
	if !v.Stale || len(v.Sessions) != 2 {
		t.Errorf("a failed read should keep the plan and mark it stale: %+v", v)
	}

	// A restart shows the kept copy before its first check.
	v, err := newSheetSource(srv.URL, cache).Sessions(ctx)
	if err != nil || len(v.Sessions) != 2 {
		t.Errorf("restart: %v, %+v", err, v.Sessions)
	}
}
