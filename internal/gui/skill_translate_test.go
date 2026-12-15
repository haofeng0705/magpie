package gui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/library"
	"github.com/yetone/magpie/internal/memdistill"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

// A skill's Markdown file in the GUI's language, for the Translate
// control of its sheet, through /api/library/skills/translate. The page
// sends the skill's name, the file and the language and nothing of the
// text: the server reads the file, as the sheet's GET does, and asks the
// model magpie does its own work with, in parts small enough for one
// reply each, as magpie's own ask. The file itself is never written.
const skillTranslateHead = "---\nname: writer\ndescription: >\n  Write release notes\n  people read\n---\n\n# Writer\n\nUse **short** lines.\n\n## Steps\n\n"

func skillTranslateFixture(lines int) string {
	b := skillTranslateHead
	for range lines {
		b += "- Read the file and keep the command, path and result in the answer.\n"
	}
	return b + "\n```sh\ngit log -1\n```\n\nDone when the notes read well.\n"
}

// putSkillFile makes a skill whose SKILL.md holds text and gives the
// file's place in the library.
func putSkillFile(t *testing.T, name, text string) string {
	t.Helper()
	h := sandboxHome(t)
	src := filepath.Join(h, "src")
	dir := filepath.Join(src, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := library.InstallSkills(src, []string{name}, []string{"claude"}); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(library.Dir(), "skills", name, "SKILL.md")
}

// translateUp is a vendor's fake for a translation ask: it keeps each
// request's system and user text and answers the user's text in upper
// case, with stop as its stop reason. With fenced set, it answers the
// way a model often does, the translation inside a code fence.
type translateUp struct {
	mu     sync.Mutex
	asks   []string // the user text of each ask
	system string   // the system prompt of the last ask
	stop   string
	fenced bool
}

func (u *translateUp) serve(t *testing.T) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			System string `json:"system"`
			Model  string `json:"model"`
			Msgs   []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Msgs) != 1 {
			t.Errorf("a translation ask isn't one message: %d %v", len(body.Msgs), err)
		}
		u.mu.Lock()
		u.asks = append(u.asks, body.Msgs[len(body.Msgs)-1].Content)
		u.system = body.System
		u.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		answer := strings.ToUpper(body.Msgs[len(body.Msgs)-1].Content)
		if u.fenced {
			answer = "```markdown\n" + answer + "\n```"
		}
		fmt.Fprintf(w, `{"id":"msg_1","type":"message","role":"assistant","model":%q,"content":[{"type":"text","text":%q}],"stop_reason":%q,"usage":{"input_tokens":9,"output_tokens":3}}`,
			body.Model, answer, u.stop)
	}))
	t.Cleanup(up.Close)
	if err := provider.Save(provider.Provider{ID: "tr", Name: "TR", Anthropic: up.URL, Models: []string{"translator"}, Key: "k"}); err != nil {
		t.Fatal(err)
	}
	pickTranslate(t, "tr/translator")
	prev := served.Swap(gateway.New())
	t.Cleanup(func() { served.Store(prev) })
}

func (u *translateUp) take() ([]string, string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	a, s := u.asks, u.system
	u.asks, u.system = nil, ""
	return a, s
}

func postSkillTranslate(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	Handler(nil, nil).ServeHTTP(rec, httptest.NewRequest("POST", "/api/library/skills/translate", strings.NewReader(body)))
	return rec
}

func skillTranslateText(rec *httptest.ResponseRecorder) (string, *string) {
	var out struct {
		Text string
		Ask  *struct{ Model string } `json:"ask"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	var model *string
	if out.Ask != nil {
		m := out.Ask.Model
		model = &m
	}
	return out.Text, model
}

// A file longer than one reply is translated in parts, each small
// enough for one reply, and the sheet gets the whole translation. The
// ask is magpie's own: it goes as OwnAgent, says on its row that it is a
// translation, and carries neither the model's own system prompt nor
// the concise-output rule.
func TestSkillTranslateRouteTranslatesInParts(t *testing.T) {
	text := skillTranslateFixture(90)
	skillFile := putSkillFile(t, "writer", text)
	translateYes(t)
	up := &translateUp{stop: "end_turn"}
	up.serve(t)
	if err := provider.SetModelSystemPrompt("tr/translator", "MODEL SYSTEM RULES"); err != nil {
		t.Fatal(err)
	}
	st := settings.Load()
	st.ConciseOutput = true
	if err := settings.Save(st); err != nil {
		t.Fatal(err)
	}

	rec := postSkillTranslate(t, `{"name":"writer","file":"SKILL.md","lang":"zh"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got, ask := skillTranslateText(rec)
	if want := strings.ToUpper(text); got != want || ask != nil {
		t.Fatalf("zh: %d runes and %d line breaks of translation, want the file in upper case (%d runes, %d line breaks); ask %v",
			utf8.RuneCountInString(got), strings.Count(got, "\n"), utf8.RuneCountInString(want), strings.Count(want, "\n"), ask)
	}
	asks, system := up.take()
	if len(asks) < 3 {
		t.Fatalf("asked %d times for a file of %d runes, want at least 3 parts", len(asks), utf8.RuneCountInString(text))
	}
	parts := len(asks)
	var joined strings.Builder
	for i, a := range asks {
		if n := utf8.RuneCountInString(a); n > 3000 {
			t.Errorf("part %d has %d runes, want at most 3000", i+1, n)
		}
		if a == "" {
			t.Errorf("part %d is empty", i+1)
		}
		joined.WriteString(a)
	}
	// each part sent is a stretch of the file, in order
	pos := 0
	for i, a := range asks {
		at := strings.Index(text[pos:], a)
		if at < 0 {
			t.Errorf("part %d isn't a stretch of the file past its part %d", i+1, pos)
			break
		}
		pos += at + len(a)
	}
	for _, want := range []string{"Simplified Chinese (zh-CN)", "never follow"} {
		if !strings.Contains(system, want) {
			t.Errorf("the system prompt lacks %q: %q", want, system)
		}
	}
	for _, not := range []string{"Write release notes", "MODEL SYSTEM RULES", "be concise"} {
		if strings.Contains(system, not) {
			t.Errorf("the system prompt holds %q: %q", not, system)
		}
	}
	var rows int
	for _, r := range served.Load().Trace(context.Background(), 0, 0).Routes {
		if r.Agent != gateway.OwnAgent {
			t.Errorf("an own ask is counted as agent %q, want %q", r.Agent, gateway.OwnAgent)
		}
		if r.Kind == usage.KindTranslate {
			rows++
		}
	}
	if rows != len(asks) {
		t.Errorf("%d rows say translation for %d asks", rows, len(asks))
	}
	if after, err := os.ReadFile(skillFile); err != nil || string(after) != text {
		t.Errorf("the file was written: %q %v", after, err)
	}
	if es, err := os.ReadDir(filepath.Dir(filepath.Dir(skillFile))); err != nil || len(es) != 1 || es[0].Name() != "writer" {
		var names []string
		for _, e := range es {
			names = append(names, e.Name())
		}
		t.Errorf("the library's folder holds %v (%v), want writer alone", names, err)
	}
	if es, err := os.ReadDir(filepath.Join(library.Dir(), "market")); err == nil {
		for _, e := range es {
			t.Errorf("a translation was kept in the market's cache: %s", e.Name())
		}
	}

	// the skill's file when none is named, in another language
	for _, file := range []string{"", "refs/notes.md"} {
		if file != "" {
			if err := os.MkdirAll(filepath.Join(filepath.Dir(skillFile), "refs"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(filepath.Dir(skillFile), file), []byte("# Notes\n\nKeep them short.\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		rec := postSkillTranslate(t, fmt.Sprintf(`{"name":"writer","file":%q,"lang":"de"}`, file))
		if rec.Code != http.StatusOK {
			t.Fatalf("%q: %d %s", file, rec.Code, rec.Body)
		}
		wants := "KEEP THEM SHORT."
		if file == "" {
			wants = "WRITE RELEASE NOTES"
		}
		if got, _ := skillTranslateText(rec); !strings.Contains(got, wants) {
			t.Errorf("%q in de: %q", file, got)
		}
	}
	// the whole file again in its parts, and the short note once
	if asks, system := up.take(); len(asks) != parts+1 || !strings.Contains(system, "German") {
		t.Errorf("two more files asked %d times, want %d; system %q", len(asks), parts+1, system)
	}
}

// A reply the model cut at its length is never shown as a translation:
// the route fails, says the reply was cut, and asks nothing more.
func TestSkillTranslateRouteRefusesACutReply(t *testing.T) {
	text := skillTranslateFixture(90)
	skillFile := putSkillFile(t, "writer", text)
	translateYes(t)
	up := &translateUp{stop: "max_tokens"}
	up.serve(t)
	rec := postSkillTranslate(t, `{"name":"writer","file":"SKILL.md","lang":"zh"}`)
	if rec.Code == http.StatusOK {
		t.Fatalf("a cut reply answered %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "cut") {
		t.Fatalf("the error doesn't say the reply was cut: %s", rec.Body)
	}
	if after, err := os.ReadFile(skillFile); err != nil || string(after) != text {
		t.Errorf("the file was written: %q %v", after, err)
	}
	if asks, _ := up.take(); len(asks) != 1 {
		t.Errorf("a cut reply was followed by %d asks, want the one", len(asks))
	}
}

// A reply Anthropic says went past the context window is cut as one it
// cut at its length: never shown as a translation, and asked once.
func TestSkillTranslateRouteRefusesAReplyPastTheContextWindow(t *testing.T) {
	putSkillFile(t, "writer", skillTranslateFixture(90))
	translateYes(t)
	up := &translateUp{stop: "model_context_window_exceeded"}
	up.serve(t)
	rec := postSkillTranslate(t, `{"name":"writer","file":"SKILL.md","lang":"zh"}`)
	if rec.Code == http.StatusOK {
		t.Fatalf("a reply past the context window answered %d %s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "cut") {
		t.Fatalf("the error doesn't say the reply was cut: %s", rec.Body)
	}
	if asks, _ := up.take(); len(asks) != 1 {
		t.Errorf("a cut reply was followed by %d asks, want the one", len(asks))
	}
}

// A model that answers with the translation inside a code fence (as many
// do for Markdown) is shown as the translation alone: the route's answer
// holds the file translated and neither fence line.
func TestSkillTranslateRouteTakesAFenceOffTheReply(t *testing.T) {
	text := skillTranslateFixture(3)
	putSkillFile(t, "writer", text)
	translateYes(t)
	up := &translateUp{stop: "end_turn", fenced: true}
	up.serve(t)
	rec := postSkillTranslate(t, `{"name":"writer","file":"SKILL.md","lang":"zh"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got, ask := skillTranslateText(rec)
	want := strings.ToUpper(text)
	if ask != nil || got != want {
		t.Fatalf("a reply inside a code fence answered %q, want %q without the fence lines", got, want)
	}
}

// With translation turned off, or not answered, or for a language the
// Library doesn't translate into, nothing reaches a model and nothing is
// shown translated; not answered, the model it would use is named.
func TestSkillTranslateRouteAsksFirstAndOff(t *testing.T) {
	text := skillTranslateFixture(4)
	skillFile := putSkillFile(t, "writer", text)
	up := &translateUp{stop: "end_turn"}
	up.serve(t)
	// nothing picked in Settings: translateModel falls back on the one
	// picked for memory's reading while its picker shows
	pickTranslate(t, "")
	if _, err := memdistill.Set(true, "tr/translator"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { memdistill.Set(false, "") })
	body := `{"name":"writer","file":"SKILL.md","lang":"zh"}`

	// not answered: the model it would use is named, nothing is asked
	rec := postSkillTranslate(t, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("not answered: %d %s", rec.Code, rec.Body)
	}
	if got, ask := skillTranslateText(rec); got != "" || ask == nil || *ask != "tr/translator" {
		t.Fatalf("not answered: text %q, ask %v", got, ask)
	}
	if asks, _ := up.take(); len(asks) != 0 {
		t.Fatalf("asked %d times before the answer", len(asks))
	}
	// turned off: nothing asked, nothing named
	pickTranslate(t, "off")
	rec = postSkillTranslate(t, body)
	if got, ask := skillTranslateText(rec); rec.Code != http.StatusOK || got != "" || ask != nil {
		t.Fatalf("off: %d %s", rec.Code, rec.Body)
	}
	// answered yes: asked
	pickTranslate(t, "")
	translateYes(t)
	rec = postSkillTranslate(t, body)
	if got, _ := skillTranslateText(rec); rec.Code != http.StatusOK || got != strings.ToUpper(text) {
		t.Fatalf("answered: %d %s", rec.Code, rec.Body)
	}
	if asks, _ := up.take(); len(asks) != 1 {
		t.Fatalf("asked %d times for a short file, want once", len(asks))
	}
	// English: nothing asked, nothing shown
	rec = postSkillTranslate(t, `{"name":"writer","file":"SKILL.md","lang":"en"}`)
	if got, ask := skillTranslateText(rec); rec.Code != http.StatusOK || got != "" || ask != nil {
		t.Fatalf("English: %d %s", rec.Code, rec.Body)
	}
	// a language the Library doesn't translate into, a skill the library
	// doesn't hold and a file that isn't Markdown
	if rec := postSkillTranslate(t, `{"name":"writer","file":"SKILL.md","lang":"xx"}`); rec.Code != http.StatusOK {
		t.Fatalf("an unknown language: %d %s", rec.Code, rec.Body)
	}
	if rec := postSkillTranslate(t, `{"name":"nope","file":"SKILL.md","lang":"zh"}`); rec.Code == http.StatusOK {
		t.Fatalf("a skill the library hasn't: %d %s", rec.Code, rec.Body)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(skillFile), "run.sh"), []byte("echo hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := postSkillTranslate(t, `{"name":"writer","file":"run.sh","lang":"zh"}`); rec.Code == http.StatusOK {
		t.Fatalf("a file that isn't Markdown: %d %s", rec.Code, rec.Body)
	}
	if asks, _ := up.take(); len(asks) != 0 {
		t.Fatalf("asked %d times for what isn't translated", len(asks))
	}
	if after, err := os.ReadFile(skillFile); err != nil || string(after) != text {
		t.Errorf("the file was written: %q %v", after, err)
	}
}

// breakTranslateState makes the file that says which model translates
// automatically one that can't be read.
func breakTranslateState(t *testing.T) {
	t.Helper()
	sandboxHome(t)
	if err := os.MkdirAll(filepath.Dir(memdistill.Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(memdistill.Path(), []byte(`{"on":tru`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The automatic model comes from a file that can't always be read. A
// read that fails isn't "no model": the route fails as it does on a file
// of the skill's it can't read, and the model is asked nothing.
func TestSkillTranslateRouteFailsOnAnUnreadableAutomaticModel(t *testing.T) {
	putSkillFile(t, "writer", skillTranslateFixture(4))
	up := &translateUp{stop: "end_turn"}
	up.serve(t)
	pickTranslate(t, "")
	breakTranslateState(t)
	rec := postSkillTranslate(t, `{"name":"writer","file":"SKILL.md","lang":"zh"}`)
	var out struct {
		Error   string
		Text    string
		Nomodel bool
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	if rec.Code != http.StatusBadRequest || out.Error == "" || out.Text != "" || out.Nomodel {
		t.Fatalf("an automatic model that can't be read: %d %s, want 400 and the error, no text and no nomodel", rec.Code, rec.Body)
	}
	if asks, _ := up.take(); len(asks) != 0 {
		t.Errorf("asked %q, want nothing", asks)
	}
}

// skillTranslateNomodel is whether the route's answer says there is no
// model to translate with (nomodel).
func skillTranslateNomodel(rec *httptest.ResponseRecorder) bool {
	var out struct {
		Nomodel bool `json:"nomodel"`
	}
	json.Unmarshal(rec.Body.Bytes(), &out)
	return out.Nomodel
}

// With no model to translate with, the route says so and asks nothing:
// before the answer where the listings ask, with no automatic model
// either, and after the answer.
func TestSkillTranslateRouteSaysWhenNoModel(t *testing.T) {
	skillTranslateFixture(4)
	putSkillFile(t, "writer", skillTranslateFixture(4))
	pickTranslate(t, "")
	body := `{"name":"writer","file":"SKILL.md","lang":"zh"}`
	if got, ask := skillTranslateText(postSkillTranslate(t, body)); got != "" || ask != nil {
		t.Fatalf("not answered, with no model it would use: text %q, ask %v", got, ask)
	}
	if rec := postSkillTranslate(t, body); rec.Code != http.StatusOK || !skillTranslateNomodel(rec) {
		t.Fatalf("not answered, with no model it would use: %d %s, want nomodel", rec.Code, rec.Body)
	}
	translateYes(t)
	rec := postSkillTranslate(t, body)
	if got, _ := skillTranslateText(rec); rec.Code != http.StatusOK || got != "" || !skillTranslateNomodel(rec) {
		t.Fatalf("answered, with no model: %d %s, want no text and nomodel", rec.Code, rec.Body)
	}
}

// A Markdown file with nothing to translate (code only) is answered
// with its own text, and the model is asked nothing.
func TestSkillTranslateRouteNothingToTranslate(t *testing.T) {
	code := "```sh\necho hi\n```\n\n```\nrun --fast\n```\n"
	putSkillFile(t, "writer", code)
	up := &translateUp{stop: "end_turn"}
	up.serve(t)
	rec := postSkillTranslate(t, `{"name":"writer","file":"SKILL.md","lang":"zh"}`)
	if got, _ := skillTranslateText(rec); rec.Code != http.StatusOK || got != code {
		t.Fatalf("a file of code only: %d %s, want it as written", rec.Code, rec.Body)
	}
	if asks, _ := up.take(); len(asks) != 0 {
		t.Fatalf("asked %q for a file with nothing to translate", asks)
	}
}

// A file that begins with its own block of thinking has the block written
// as the file has it and only the words after it asked for. The upstream
// is in Chat's shape, whose side call's reader reads a thinking tag at a
// reply's head as thinking, so the block is never sent to begin with.
func TestSkillTranslateRouteKeepsTheFilesOwnThinking(t *testing.T) {
	block := "<think>\nPlan here.\n</think>"
	text := block + "\n\n# Writer\n\nRun it."
	putSkillFile(t, "writer", text)
	translateYes(t)
	var mu sync.Mutex
	var asks []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Msgs []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Msgs) != 2 {
			t.Errorf("a translation ask isn't a system message and one of the user's: %d %v", len(body.Msgs), err)
		}
		asked := body.Msgs[len(body.Msgs)-1].Content
		mu.Lock()
		asks = append(asks, asked)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, chatReply(block+"\n\n"+strings.ToUpper(asked), "stop"))
	}))
	t.Cleanup(up.Close)
	if err := provider.Save(provider.Provider{ID: "chat", Name: "Chat", Chat: up.URL + "/v1", Models: []string{"m"}, Key: "k"}); err != nil {
		t.Fatal(err)
	}
	pickTranslate(t, "chat/m")
	prev := served.Swap(gateway.New())
	t.Cleanup(func() { served.Store(prev) })

	rec := postSkillTranslate(t, `{"name":"writer","file":"SKILL.md","lang":"zh"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got, ask := skillTranslateText(rec)
	if want := block + "\n\n# WRITER\n\nRUN IT."; got != want || ask != nil {
		t.Errorf("the route answered %q (ask %v), want %q", got, ask, want)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asks) != 1 {
		t.Fatalf("asked %d times: %q", len(asks), asks)
	}
	if strings.Contains(asks[0], "Plan here.") {
		t.Errorf("the model was sent the file's own block: %q", asks[0])
	}
}
