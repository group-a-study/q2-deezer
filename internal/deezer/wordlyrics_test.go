package deezer

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Word-timed lyrics embed as enhanced LRC: the line's stamp, each word's at its start, the last
// word's end after it; spaces only where Deezer's words need them; empty lines and words left out.
func TestWordLyricsText(t *testing.T) {
	lines := []WordLine{
		{StartMS: 12_340, EndMS: 15_900, Words: []Word{{12_340, 12_700, "We "}, {12_700, 13_100, "could've"},
			{13_100, 13_500, "had"}, {13_500, 13_900, "it"}, {13_900, 14_800, "all,"}, {14_800, 15_200, " "}}},
		{StartMS: 20_000, EndMS: 21_000, Words: nil},
		{StartMS: 0, EndMS: 0, Words: []Word{{63_010, 63_500, "Roll"}, {63_500, 63_500, "ing"}}}, // a word's end unknown
		{StartMS: 70_000, Words: []Word{{70_000, 70_400, "東京"}, {70_400, 70_800, "タワー"}, {70_800, 71_000, "!"}}},
		{StartMS: 80_000, Words: []Word{{80_000, 80_300, "Hey"}, {80_300, 80_600, ", you"}, {80_600, 81_000, "(oh)"}}},
	}
	want := "[00:12.34]<00:12.34>We <00:12.70>could've <00:13.10>had <00:13.50>it <00:13.90>all,<00:14.80>\n" +
		"[01:03.01]<01:03.01>Roll <01:03.50>ing\n" +
		"[01:10.00]<01:10.00>東京<01:10.40>タワー<01:10.80>!<01:11.00>\n" +
		"[01:20.00]<01:20.00>Hey<01:20.30>, you <01:20.60>(oh)<01:21.00>\n"
	if got := WordLyricsText(lines); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := WordLyricsText(nil); got != "" {
		t.Errorf("none: %q", got)
	}
}

// pipe serves Deezer's auth and GraphQL for the tests: a token for the arl, then the lyrics asked
// for with it; how many tokens it handed out.
func pipe(t *testing.T, answer func(id string) any) (*Client, *int) {
	t.Helper()
	tokens := new(int)
	mux := http.NewServeMux()
	mux.HandleFunc("/auth", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !strings.Contains(r.Header.Get("Cookie"), "arl=the-arl") {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		*tokens++
		json.NewEncoder(w).Encode(map[string]string{"jwt": "jwt1"})
	})
	mux.HandleFunc("/pipe", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer jwt1" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		var q struct {
			Query     string
			Variables struct{ TrackID string }
		}
		json.NewDecoder(r.Body).Decode(&q)
		if !strings.Contains(q.Query, "synchronizedWordByWordLines") {
			t.Errorf("query %q", q.Query)
		}
		json.NewEncoder(w).Encode(answer(q.Variables.TrackID))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	oldAuth, oldPipe := pipeAuthURL, pipeURL
	pipeAuthURL, pipeURL = srv.URL+"/auth", srv.URL+"/pipe"
	t.Cleanup(func() { pipeAuthURL, pipeURL = oldAuth, oldPipe })
	return &Client{arl: "the-arl", http: srv.Client()}, tokens
}

// The lyrics come from pipe.deezer.com with a token for the arl, asked for once and used again;
// a song with no word-timed lines, or a GraphQL error, gives none.
func TestWordLyrics(t *testing.T) {
	c, tokens := pipe(t, func(id string) any {
		switch id {
		case "3135556":
			return map[string]any{"data": map[string]any{"track": map[string]any{"id": id, "lyrics": map[string]any{
				"synchronizedWordByWordLines": []any{map[string]any{"start": 1500, "end": 2600.4, "words": []any{
					map[string]any{"start": 1500, "end": 1900, "word": "Here "},
					map[string]any{"start": 1900, "end": 2600.4, "word": "we"}}}}}}}}
		case "7":
			return map[string]any{"data": map[string]any{"track": map[string]any{"id": id, "lyrics": map[string]any{
				"synchronizedWordByWordLines": nil}}}}
		default:
			return map[string]any{"data": map[string]any{"track": nil}, "errors": []any{map[string]any{"message": "not found"}}}
		}
	})
	lines, err := c.WordLyrics("3135556")
	if err != nil || len(lines) != 1 || lines[0].EndMS != 2600 || len(lines[0].Words) != 2 || lines[0].Words[1].Text != "we" {
		t.Fatalf("got %+v, %v", lines, err)
	}
	if got := c.LyricsTag("3135556"); got != "[00:01.50]<00:01.50>Here <00:01.90>we<00:02.60>\n" {
		t.Errorf("tag %q", got)
	}
	if lines, err := c.WordLyrics("7"); err != nil || lines != nil {
		t.Errorf("line-timed only: %+v, %v", lines, err)
	}
	if _, err := c.WordLyrics("8"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("error: %v", err)
	}
	if *tokens != 1 {
		t.Errorf("%d tokens asked for", *tokens)
	}
}

// A token the pipe turns down is asked for again next time.
func TestWordLyricsStaleToken(t *testing.T) {
	c, tokens := pipe(t, func(string) any { return map[string]any{} })
	c.pipeJWT, c.pipeAt = "old", time.Now() // fresh, but refused
	if _, err := c.WordLyrics("1"); err == nil {
		t.Fatal("a refused token read as lyrics")
	}
	if _, err := c.WordLyrics("1"); err != nil || *tokens != 1 {
		t.Errorf("again: %v, %d tokens", err, *tokens)
	}
}
