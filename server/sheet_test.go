package gymserver

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

const (
	sheetA = ",1 ПОДХОД\n1 мая,ВЕС\nСИЛОВОЙ БЛОК\nЖим,10,12\n"
	sheetB = sheetA + ",1 ПОДХОД\n2 мая,ВЕС\nСИЛОВОЙ БЛОК\nТяга,20,10\n"
)

// xlsx is a one-tab workbook with the given 1-based rows hidden, all that
// gym reads of the xlsx export.
func xlsx(t *testing.T, hidden ...int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprint(f, `<worksheet><sheetData><row r="1"/>`)
	for _, r := range hidden {
		fmt.Fprintf(f, `<row r="%d" hidden="1"/>`, r)
	}
	fmt.Fprint(f, `</sheetData></worksheet>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// sheetServer answers the CSV and xlsx exports of body with hidden rows hidden.
func sheetServer(t *testing.T, body *string, hidden *[]int, up *bool) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !*up:
			http.Error(w, "down", http.StatusBadGateway)
		case r.URL.Query().Get("format") == "xlsx":
			w.Write(xlsx(t, *hidden...))
		default:
			w.Write([]byte(*body))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCheckTakesTheSheetOnlyWhenItChanged(t *testing.T) {
	body, hidden, up := sheetA, []int(nil), true
	srv := sheetServer(t, &body, &hidden, &up)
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

	// The coach hides the second Session's exercise (row 8): the CSV is the
	// same, but the exercise is gone.
	hidden = []int{8}
	if err := s.Check(ctx); err != nil {
		t.Fatal(err)
	}
	v, _ = s.Sessions(ctx)
	if len(v.Sessions) != 2 || len(v.Sessions[1].Blocks[0].Groups) != 0 {
		t.Fatalf("a hidden exercise is still shown: %+v", v.Sessions[1])
	}

	// A Session hidden whole stays, every row of it.
	hidden = []int{1, 2, 3, 4}
	if err := s.Check(ctx); err != nil {
		t.Fatal(err)
	}
	v, _ = s.Sessions(ctx)
	if len(v.Sessions) != 2 || len(v.Sessions[0].Blocks[0].Groups) != 1 || len(v.Sessions[1].Blocks[0].Groups) != 1 {
		t.Fatalf("a hidden Session lost rows: %+v", v.Sessions)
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
