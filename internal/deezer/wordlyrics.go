package deezer

// Q2 Pod: Deezer's word-by-word lyrics, as Deezer's own players ask pipe.deezer.com's GraphQL for
// them (a JSON web token from auth.deezer.com for the arl first), embedded as enhanced LRC (A2): a
// line's "[mm:ss.xx]" stamp, then "<mm:ss.xx>" before each word at its start and one after the last
// at its end. Q2 Pod's lyrics page lights each word as it is sung from these; a line-timed LRC
// lights a line at a time, its words at a guessed pace.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// pipeAuthURL and pipeURL are Deezer's; tests point them at a server.
var (
	pipeAuthURL = "https://auth.deezer.com/login/arl?jo=p&rto=c&i=c"
	pipeURL     = "https://pipe.deezer.com/api"
)

// pipeTokenFor is how long a token is used before another is asked for: Deezer's last about an hour.
const pipeTokenFor = 30 * time.Minute

// WordLine is a line of word-timed lyrics: its start and end, and its words', in milliseconds.
type WordLine struct {
	StartMS, EndMS int64
	Words          []Word
}

// Word is a word of a WordLine, as Deezer splits it (its own trailing space or none).
type Word struct {
	StartMS, EndMS int64
	Text           string
}

// pipeToken is the session's token for pipe.deezer.com, asked for once every pipeTokenFor.
func (c *Client) pipeToken() (string, error) {
	c.pipeMu.Lock()
	defer c.pipeMu.Unlock()
	if c.pipeJWT != "" && time.Since(c.pipeAt) < pipeTokenFor {
		return c.pipeJWT, nil
	}
	req, err := http.NewRequest(http.MethodPost, pipeAuthURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Cookie", c.cookie())
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return "", classifyNet(err)
	}
	defer resp.Body.Close()
	var r struct {
		JWT string `json:"jwt"`
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("deezer auth: %s", resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return "", err
	}
	if r.JWT == "" {
		return "", fmt.Errorf("deezer auth: no token")
	}
	c.pipeJWT, c.pipeAt = r.JWT, time.Now()
	return r.JWT, nil
}

const wordQuery = `query SynchronizedTrackLyrics($trackId: String!) {
  track(trackId: $trackId) {
    id
    lyrics {
      id
      synchronizedWordByWordLines {
        start
        end
        words {
          start
          end
          word
        }
      }
    }
  }
}`

// WordLyrics is the song's word-timed lyrics; none (and no error) when Deezer has only line-timed
// ones or none.
func (c *Client) WordLyrics(trackID string) ([]WordLine, error) {
	jwt, err := c.pipeToken()
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]any{
		"operationName": "SynchronizedTrackLyrics",
		"variables":     map[string]string{"trackId": trackID},
		"query":         wordQuery,
	})
	req, err := http.NewRequest(http.MethodPost, pipeURL, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, classifyNet(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized { // the token gone stale early: another next time
			c.pipeMu.Lock()
			c.pipeJWT = ""
			c.pipeMu.Unlock()
		}
		return nil, fmt.Errorf("deezer pipe: %s", resp.Status)
	}
	var r struct {
		Data struct {
			Track *struct {
				Lyrics *struct {
					Lines []struct {
						Start, End json.Number
						Words      []struct {
							Start, End json.Number
							Word       string
						}
					} `json:"synchronizedWordByWordLines"`
				}
			}
		}
		Errors []struct {
			Message string
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, err
	}
	if r.Data.Track == nil && len(r.Errors) > 0 {
		return nil, fmt.Errorf("deezer pipe: %s", r.Errors[0].Message)
	}
	if r.Data.Track == nil || r.Data.Track.Lyrics == nil {
		return nil, nil
	}
	var out []WordLine
	for _, l := range r.Data.Track.Lyrics.Lines {
		wl := WordLine{StartMS: msOf(l.Start), EndMS: msOf(l.End)}
		for _, w := range l.Words {
			wl.Words = append(wl.Words, Word{StartMS: msOf(w.Start), EndMS: msOf(w.End), Text: w.Word})
		}
		out = append(out, wl)
	}
	return out, nil
}

// msOf is a JSON number of milliseconds, whole or not; 0 for none.
func msOf(n json.Number) int64 {
	f, err := n.Float64()
	if err != nil || f < 0 {
		return 0
	}
	return int64(f + .5)
}

// lrcStamp is ms as LRC's mm:ss.xx.
func lrcStamp(ms int64) string {
	ms = max(ms, 0)
	return fmt.Sprintf("%02d:%02d.%02d", ms/60000, ms/1000%60, ms/10%100)
}

// spaced is whether a space goes between words a and b as Deezer gives them: none when either has
// its own, before punctuation that closes, after punctuation that opens, nor between Chinese,
// Japanese or Korean characters, which aren't written spaced.
func spaced(a, b string) bool {
	x, _ := utf8.DecodeLastRuneInString(a)
	y, _ := utf8.DecodeRuneInString(b)
	if a == "" || b == "" || unicode.IsSpace(x) || unicode.IsSpace(y) {
		return false
	}
	if strings.ContainsRune(",.!?;:)]}…’”", y) || strings.ContainsRune("([{‘“", x) {
		return false
	}
	cjk := func(r rune) bool {
		return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) ||
			(r >= 0x3000 && r <= 0x303f) || (r >= 0xff00 && r <= 0xffef)
	}
	return !cjk(x) && !cjk(y)
}

// WordLyricsText is lines as LyricsTag embeds them: each line "[start]<w1>word <w2>word<end>\n",
// its words' own stamps and the last one's end; lines with no words left out. "" with none.
func WordLyricsText(lines []WordLine) string {
	var b strings.Builder
	for _, l := range lines {
		var words []Word
		for _, w := range l.Words {
			if strings.TrimSpace(w.Text) != "" {
				words = append(words, w)
			}
		}
		if len(words) == 0 {
			continue
		}
		start := l.StartMS
		if start <= 0 || start > words[0].StartMS {
			start = words[0].StartMS
		}
		fmt.Fprintf(&b, "[%s]", lrcStamp(start))
		prev := ""
		for _, w := range words {
			text := strings.ReplaceAll(strings.ReplaceAll(w.Text, "\n", " "), "\r", " ")
			if prev != "" && spaced(prev, text) {
				b.WriteByte(' ')
			}
			if prev != "" && unicode.IsSpace(rune(text[0])) { // its space before its stamp
				b.WriteString(text[:len(text)-len(strings.TrimLeftFunc(text, unicode.IsSpace))])
				text = strings.TrimLeftFunc(text, unicode.IsSpace)
			}
			fmt.Fprintf(&b, "<%s>%s", lrcStamp(w.StartMS), text)
			prev = text
		}
		last := words[len(words)-1]
		end := last.EndMS // the last word's own end, not the line's: a held breath after it isn't sung
		if end <= last.StartMS {
			end = l.EndMS
		}
		if end > last.StartMS {
			fmt.Fprintf(&b, "<%s>", lrcStamp(end))
		}
		b.WriteByte('\n')
	}
	return b.String()
}
