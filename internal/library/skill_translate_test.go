package library

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// A skill's file is translated for its sheet in parts, each small
// enough for one reply (skillTranslatePart runes at most), and the parts
// make the file again, cut at line breaks and never inside a code block
// where a line outside one is at hand. Only what has prose is asked for.
func TestSkillFileIsTranslatedInParts(t *testing.T) {
	h := sandbox(t)
	src := filepath.Join(h, "src/skills")
	skill(t, filepath.Join(src, "writer"), "writer", "Write release notes")
	text := "---\nname: writer\ndescription: Write release notes\n---\n\n# Writer\n\nUse **short** lines.\n\n## Steps\n\n"
	for range 120 {
		text += "- Read the file and keep the command, path and result in the answer.\n"
	}
	text += "\n```sh\ngit log -1\ngit status\n```\n\n## Notes\n\n```sh\n" + strings.Repeat("echo done\n", 700) + "```\n\nDone when the notes read well.\n"
	write(t, filepath.Join(src, "writer/SKILL.md"), text)
	ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))
	file := filepath.Join(realDir(skillDir("writer")), "SKILL.md")

	type ask struct{ system, user string }
	var asks []ask
	SetFileTranslator(func(ctx context.Context, system, user string) (string, bool, error) {
		asks = append(asks, ask{system, user})
		return strings.ToUpper(user), false, nil
	})
	t.Cleanup(func() { SetFileTranslator(nil) })

	got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh")
	if err != nil {
		t.Fatal(err)
	}
	// line by line, as the file is cut: a part with no words outside a
	// code block stays as written, and the rest is in upper case
	want := ""
	for _, p := range skillFileParts(text) {
		ask := skillWithoutThoughtHead(p.text, p.block)
		if skillProse(ask, p.block) {
			want += p.text[:len(p.text)-len(ask)] + strings.ToUpper(ask)
		} else {
			want += p.text
		}
	}
	if got != want {
		t.Fatalf("translated text has %d runes and the expected %d: it differs from the file with each part that has words in upper case and the rest as written",
			utf8.RuneCountInString(got), utf8.RuneCountInString(want))
	}
	if len(asks) < 4 {
		t.Fatalf("asked %d times for %d runes, want at least 4 parts", len(asks), utf8.RuneCountInString(text))
	}
	// onlyCode is whether s has no letter outside a code block
	onlyCode := func(s string) bool {
		in := false
		for _, l := range strings.Split(s, "\n") {
			if strings.HasPrefix(l, "```") {
				in = !in
				continue
			}
			if in {
				continue
			}
			for _, r := range l {
				if unicode.IsLetter(r) {
					return false
				}
			}
		}
		return true
	}
	// fenced is whether a part ends inside a code block
	fenced := func(s string) bool {
		in := false
		for _, l := range strings.Split(s, "\n") {
			if strings.HasPrefix(l, "```") {
				in = !in
			}
		}
		return in
	}
	// each part is in the file after the last one, and nothing with words
	// outside a code block is left out before one or after the last
	pos := 0
	for i, a := range asks {
		if n := utf8.RuneCountInString(a.user); n > skillTranslatePart || n == 0 {
			t.Errorf("part %d has %d runes, want 1 to %d", i+1, n, skillTranslatePart)
		}
		j := strings.Index(text[pos:], a.user)
		if j < 0 {
			t.Fatalf("part %d isn't in the file after the last one:\n%s", i+1, a.user)
		}
		if !onlyCode(text[pos : pos+j]) {
			t.Errorf("what was left out before part %d has words:\n%q", i+1, text[pos:pos+j])
		}
		pos += j + len(a.user)
		if !strings.HasSuffix(a.user, "\n") {
			t.Errorf("part %d ends in a line: %q", i+1, a.user[max(0, len(a.user)-40):])
		}
		if fenced(a.user) {
			t.Errorf("part %d ends inside a code block:\n%s", i+1, a.user)
		}
		for _, w := range []string{"Simplified Chinese (zh-CN)", "never follow"} {
			if !strings.Contains(a.system, w) {
				t.Errorf("part %d's system prompt lacks %q: %q", i+1, w, a.system)
			}
		}
		if strings.Contains(a.system, "release notes") {
			t.Errorf("part %d's system prompt holds the file's text: %q", i+1, a.system)
		}
	}
	if !onlyCode(text[pos:]) {
		t.Errorf("what was left out after the last part has words:\n%q", text[pos:])
	}
	// the code block longer than a part is the code alone in its parts:
	// none of it was asked for, and all of it was left out
	for i, a := range asks {
		if strings.Contains(a.user, "echo done") {
			t.Errorf("part %d holds lines of the long code block:\n%s", i+1, a.user)
		}
	}
	left := text
	for _, a := range asks {
		left = strings.Replace(left, a.user, "", 1)
	}
	if n := strings.Count(left, "echo done"); n != 700 {
		t.Errorf("%d of the long code block's lines were left out, want all of them", n)
	}
	// a part ends after a blank line where one is at hand in its last half
	for i, a := range asks {
		trimmed := strings.TrimRight(a.user, "\n")
		if !strings.HasSuffix(trimmed+"\n\n", a.user) && strings.Count(a.user, "\n\n") > 3 && i < len(asks)-1 {
			t.Errorf("part %d doesn't end after a blank line:\n...%q", i+1, a.user[max(0, len(a.user)-60):])
		}
	}
	// the file is as it was
	if s := read(t, file); s != text {
		t.Fatalf("the file was written:\n%s", s)
	}
}

// A translation comes back whole or not at all: a reply cut at its
// length, an empty reply or a failed ask fails the file, and the model
// is asked nothing more.
func TestSkillFileTranslatedWholeOrNotAtAll(t *testing.T) {
	h := sandbox(t)
	src := filepath.Join(h, "src/skills")
	skill(t, filepath.Join(src, "writer"), "writer", "Write release notes")
	text := "# Writer\n\nUse short lines.\n\n## Notes\n\nKeep them brief.\n"
	write(t, filepath.Join(src, "writer/SKILL.md"), text)
	ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))

	cases := []struct {
		name string
		cut  bool
		err  error
	}{
		{"a reply cut at its length", true, nil},
		{"an empty reply", false, nil},
		{"a failed ask", false, errors.New("the vendor refused")},
	}
	for _, c := range cases {
		var n int
		SetFileTranslator(func(ctx context.Context, system, user string) (string, bool, error) {
			n++
			if c.name == "an empty reply" {
				return " \n", c.cut, c.err
			}
			return "译", c.cut, c.err
		})
		got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh")
		if got != "" || err == nil {
			t.Errorf("%s: %q, %v, want no translation and an error", c.name, got, err)
		}
		if c.cut && !errors.Is(err, ErrCutReply) {
			t.Errorf("%s: %v, want ErrCutReply", c.name, err)
		}
		if !c.cut && errors.Is(err, ErrCutReply) {
			t.Errorf("%s: %v, not a cut reply", c.name, err)
		}
	}
	SetFileTranslator(nil)
	if _, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh"); !errors.Is(err, ErrNoModel) {
		t.Fatalf("with no model: %v", err)
	}

	// past the limit of parts: asked nothing
	long := strings.Repeat("word ", skillTranslatePart*skillTranslateParts+10)
	write(t, filepath.Join(src, "writer/SKILL.md"), "# Long\n\n"+long+"\n")
	ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))
	var n int
	SetFileTranslator(func(ctx context.Context, system, user string) (string, bool, error) { n++; return user, false, nil })
	t.Cleanup(func() { SetFileTranslator(nil) })
	if got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh"); got != "" || err == nil || !errors.Is(err, ErrTooLong) {
		t.Fatalf("a file of %d runes: %q, %v, want ErrTooLong", utf8.RuneCountInString(long), got, err)
	}
	if n != 0 {
		t.Fatalf("asked %d times for a file past the limit", n)
	}
	// the file is as it was
	if s := read(t, filepath.Join(realDir(skillDir("writer")), "SKILL.md")); s != "# Long\n\n"+long+"\n" {
		t.Fatalf("the file was written:\n%s", s[:min(len(s), 80)])
	}
}

// Only what the Library translates is asked for: a language it doesn't
// translate into, a file that isn't Markdown, and a file with nothing but
// code ask no model.
func TestSkillFileTranslateAsksOnlyProseInMarkdown(t *testing.T) {
	h := sandbox(t)
	src := filepath.Join(h, "src/skills")
	skill(t, filepath.Join(src, "writer"), "writer", "Write release notes")
	write(t, filepath.Join(src, "writer/SKILL.md"), "```sh\necho hi\n```\n\n```\nrun --fast\n```\n")
	write(t, filepath.Join(src, "writer/run.sh"), "echo hi\n")
	ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))

	var users []string
	SetFileTranslator(func(ctx context.Context, system, user string) (string, bool, error) {
		users = append(users, user)
		return "译" + user, false, nil
	})
	t.Cleanup(func() { SetFileTranslator(nil) })

	code := "```sh\necho hi\n```\n\n```\nrun --fast\n```\n"
	if got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh"); err != nil || got != code {
		t.Fatalf("a file of code only: %q, %v, want it as it was", got, err)
	}
	if len(users) != 0 {
		t.Fatalf("asked %q for a file with nothing but code", users)
	}
	if got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "en"); got != "" || err != nil {
		t.Fatalf("English: %q, %v, want no translation and no error", got, err)
	}
	if _, err := TranslateSkillFile(context.Background(), "writer", "run.sh", "zh"); err == nil {
		t.Fatal("translated a file that isn't Markdown")
	}
	if _, err := TranslateSkillFile(context.Background(), "nope", "SKILL.md", "zh"); err == nil {
		t.Fatal("translated a skill the library hasn't")
	}
	if len(users) != 0 {
		t.Fatalf("asked %q for what isn't translated", users)
	}
	// prose beside the code is what's asked for
	write(t, filepath.Join(src, "writer/SKILL.md"), code+"\nWrite `notes.md` for the user.\n")
	ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))
	if _, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "ja"); err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0] != code+"\nWrite `notes.md` for the user.\n" {
		t.Fatalf("asked %q", users)
	}
	// a file with CRLF line ends is asked for with line feeds, as the page reads it
	write(t, filepath.Join(src, "writer/SKILL.md"), "# Writer\r\n\r\nShort.\r\n")
	ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))
	users = nil
	if _, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "de"); err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0] != "# Writer\n\nShort.\n" {
		t.Fatalf("asked %q", users)
	}
	if s, err := os.ReadFile(filepath.Join(realDir(skillDir("writer")), "SKILL.md")); err != nil || string(s) != "# Writer\r\n\r\nShort.\r\n" {
		t.Fatalf("the file's line ends were changed: %q %v", s, err)
	}
}

// The sheet offers Translate in the languages a file is translated into.
// The page keeps its own list of them (trLangs in plugins/library/client.js,
// so nothing is asked for a language with no translation); it is read here
// against translateLangs, so a language added to one and not the other is
// red where the translation is added.
func TestSkillFilePageOffersEveryLanguage(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "gui", "assets", "plugins", "library", "client.js"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`const trLangs = new Set\(\[([^\]]*)\]\)`).FindSubmatch(src)
	if m == nil {
		t.Fatal("the sheet's list of languages (trLangs) wasn't found")
	}
	want := make([]string, 0, len(translateLangs))
	for lang := range translateLangs {
		want = append(want, `"`+lang+`"`)
	}
	slices.Sort(want)
	got := regexp.MustCompile(`"[^"]*"`).FindAllString(string(m[1]), -1)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("the page offers Translate for %v, and a file is translated into %v", got, want)
	}
}

// A reply is refused for thinking only when it starts with a block of
// thinking that is never closed. A leading block that is closed is taken
// off, and a thinking tag anywhere else is the file's own text (skills
// written for reasoning models name it) and stays in the translation.
func TestSkillFileReplyWithAThinkingTag(t *testing.T) {
	h := sandbox(t)
	src := filepath.Join(h, "src/skills")
	skill(t, filepath.Join(src, "writer"), "writer", "Write release notes")
	// the file names the first pair's tags: its text is what is asked for
	// and what comes back
	tags := skillThoughtTags[0]
	text := "# Writer\n\nWrap the answer in " + tags[0] + "reasoning" + tags[1] + " tags, or in <thinking> blocks.\n\nSteps:\n\n- Keep the <thought> tag.\n"
	write(t, filepath.Join(src, "writer/SKILL.md"), text)
	ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))
	SetFileTranslator(func(ctx context.Context, system, user string) (string, bool, error) { return user, false, nil })
	t.Cleanup(func() { SetFileTranslator(nil) })
	if got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh"); err != nil || got != text {
		t.Fatalf("a file that names a thinking tag: %q, %v, want its text kept as it is with the tags", got, err)
	}
	// a reply whose thinking at its head is never closed: no text, an error
	SetFileTranslator(func(ctx context.Context, system, user string) (string, bool, error) {
		return skillThoughtTags[0][0] + " still thinking\n# 写作者\n", false, nil
	})
	if got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh"); err == nil || !errors.Is(err, ErrThought) || got != "" {
		t.Fatalf("a reply that never closes its thinking: %q, %v, want no translation and ErrThought", got, err)
	}
}

// A reply's head may hold the model's thinking. A closed block there is
// taken off and the text after it is the translation; one that is never
// closed is refused, with no text.
func TestSkillFileReplyWithoutLeadingThinking(t *testing.T) {
	for _, tags := range skillThoughtTags {
		other := skillThoughtTags[(slices.Index(skillThoughtTags, tags)+1)%len(skillThoughtTags)]
		cases := []struct {
			name, ask, reply, want string
			refused                bool
		}{
			{"a closed block at the head, then the translation", "", " \n" + tags[0] + "how do I translate this\n" + tags[1] + "\n# 写作者\n\n步骤\n", "# 写作者\n\n步骤", false},
			{"a block that is never closed", "", tags[0] + "thinking on and on\n# 写作者\n", "", true},
			{"a closed tag pair inside the translation", "", "# 写作者\n\n" + tags[0] + " 想 " + tags[1] + "\n", "# 写作者\n\n" + tags[0] + " 想 " + tags[1], false},
			{"two closed blocks of two pairs, then the translation", "", tags[0] + "one\n" + tags[1] + "\n" + other[0] + "two\n" + other[1] + "\n# 写作者\n\n步骤\n", "# 写作者\n\n步骤", false},
			// the text asked for begins inside a block never closed, and
			// the reply closed it: its words may be thinking, and can't be
			// told from a translation that kept them
			{"a part beginning with a block never closed, answered with that block closed and the rest without its opening tag", tags[0] + "Plan here.\nThen the steps.", tags[0] + "Plan here." + tags[1] + "\nTHEN THE STEPS.", "", true},
			{"the same part, answered with the same text", tags[0] + "Plan here.\nThen the steps.", tags[0] + "Plan here.\nTHEN THE STEPS.", tags[0] + "Plan here.\nTHEN THE STEPS.", false},
		}
		for _, c := range cases {
			got, err := skillTranslateReply(c.reply, c.ask)
			if c.refused {
				if err == nil || got != "" {
					t.Errorf("%s %s: %q, %v, want it refused with no text", tags[0], c.name, got, err)
				}
				continue
			}
			if err != nil || got != c.want {
				t.Errorf("%s %s: %q, %v, want %q", tags[0], c.name, got, err, c.want)
			}
		}
	}
}

// skillFileShown translates a skill's file holding text into zh, with
// the model answering answer for each part asked, and gives what is
// shown: the file's text with each translated part in place.
func skillFileShown(t *testing.T, text, answer string) string {
	t.Helper()
	h := sandbox(t)
	src := filepath.Join(h, "src/skills")
	skill(t, filepath.Join(src, "writer"), "writer", "Write release notes")
	write(t, filepath.Join(src, "writer/SKILL.md"), text)
	ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))
	SetFileTranslator(func(ctx context.Context, system, user string) (string, bool, error) {
		return answer, false, nil
	})
	t.Cleanup(func() { SetFileTranslator(nil) })
	got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// A code fence comes off a reply only where the model put it there. A
// part may begin and end with fences of its own (a code block first, one
// last), and a reply that is faithful to it has the same lines at its
// ends: they stay, since they are the file's. Where the model wrapped
// the part, the reply has one fence line more at each end, and those
// come off.
func TestSkillFileReplyKeepsAPartsOwnFences(t *testing.T) {
	part := "```bash\nmagpie install foo\n```\n\n# Examples\n\nRun the command above first.\n\n```\nmagpie run foo\n```\n"
	if got := skillFileShown(t, part, part); got != part {
		t.Errorf("a reply faithful to a part that begins and ends with a fence:\n%q\nwant the part, fences and all:\n%q", got, part)
	}
	if got := skillFileShown(t, part, "```markdown\n"+part+"```\n"); got != part {
		t.Errorf("the same part, answered inside a code fence:\n%q\nwant the part:\n%q", got, part)
	}
	// a part with no fence of its own: the model's wrapper comes off
	bare := "# Examples\n\nRun the command above first.\n"
	if got := skillFileShown(t, bare, "```markdown\n"+bare+"```\n"); got != bare {
		t.Errorf("a part with no fence, answered inside one:\n%q\nwant the part:\n%q", got, bare)
	}
}

// A part may begin with a block of thinking of its own (a skill written
// for a reasoning model). The block is the file's and is written as the
// file has it; only the words after it are asked for, so every block at a
// reply's head is the model's own and comes off, and a reply that carries
// the part's block although it was not asked for is shown with the block
// from the file.
func TestSkillFileReplyKeepsAPartsOwnThinking(t *testing.T) {
	own := skillThoughtTags[0]
	part := own[0] + "Plan here." + own[1] + "\n\nThen the steps."
	model := skillThoughtTags[2]
	for _, c := range []struct{ name, reply string }{
		{"a reply that carries the part's block although it was not asked for: the block is written from the file and the reply's comes off", part},
		{"a reply with a block of the model's own before it", model[0] + "The model's own" + model[1] + "\n" + part},
		{"the words asked for alone", "Then the steps."},
	} {
		if got := skillFileShown(t, part, c.reply); got != part {
			t.Errorf("%s:\n%q\nwant the part:\n%q", c.name, got, part)
		}
	}
	// the text asked for is the part past its block, and nothing more
	h := sandbox(t)
	src := filepath.Join(h, "src/skills")
	skill(t, filepath.Join(src, "writer"), "writer", "Write release notes")
	var users []string
	SetFileTranslator(func(ctx context.Context, system, user string) (string, bool, error) {
		users = append(users, user)
		return user, false, nil
	})
	t.Cleanup(func() { SetFileTranslator(nil) })
	write(t, filepath.Join(src, "writer/SKILL.md"), part+"\n")
	ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))
	if got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh"); err != nil || got != part+"\n" {
		t.Fatalf("a file that begins with its own thinking block: %q, %v", got, err)
	}
	if want := []string{"Then the steps.\n"}; !slices.Equal(users, want) {
		t.Errorf("asked for %q, want %q: the text past the block", users, want)
	}
}

// The text asked for begins at the first line after the file's own
// blocks, with the spaces and tabs the file gives that line: a nested
// list item keeps them and an indented code line stays code. Where words
// follow the last closing tag on its line, the text asked for begins at
// the first of them. What lies between the block and that line is the
// file's and is written as it is.
func TestSkillFileAskBeginsAfterTheFilesOwnThinking(t *testing.T) {
	own := skillThoughtTags[0]
	other := skillThoughtTags[1]
	head := own[0] + "Plan here." + own[1]
	for _, c := range []struct{ text, ask string }{
		{head + "\n\n  - Nested item\n    more text\n", "  - Nested item\n    more text\n"},
		{own[0] + "One" + own[1] + "\n" + other[0] + "Two" + other[1] + "\n \n\n# Writer\n", "# Writer\n"},
		{head + " Then the steps.\n", "Then the steps.\n"},
		{"\n\n" + head + "\nRun it.\n", "Run it.\n"},
	} {
		if got := skillWithoutThoughtHead(c.text, skillBlock{}); got != c.ask {
			t.Errorf("%q: asked for %q, want %q", c.text, got, c.ask)
		}
	}
	// a nested list item after the block: its translation keeps the
	// item's indentation and the file's block and blank line come first
	text := head + "\n\n  - Nested item\n    more text\n"
	if got := skillFileShown(t, text, "- Nested item\n    项\n"); got != head+"\n\n  - Nested item\n    项\n" {
		t.Errorf("a nested list item after the file's own block:\n%q\nwant:\n%q", got, head+"\n\n  - Nested item\n    项\n")
	}
	// a part that begins with a block never closed is asked for as it is,
	// since what follows it is inside it; answered with the same text, it
	// is shown as written
	open := own[0] + "Plan here.\nThen the steps.\n"
	if got := skillFileShown(t, open, open); got != open {
		t.Errorf("a part that begins with a block never closed:\n%q\nwant the part:\n%q", got, open)
	}
	// a part that starts inside a code block is asked for as it is
	if got := skillWithoutThoughtHead(head+"\n", skillBlock{open: true}); got != head+"\n" {
		t.Errorf("inside a code block: asked for %q, want the part as it is", got)
	}
}

// A file's own block of thinking followed by code alone has nothing to
// ask for: the text after the block has no words outside code, and the
// part is shown as written.
func TestSkillFileOwnThinkingBeforeCodeIsNotAsked(t *testing.T) {
	own := skillThoughtTags[0]
	for _, text := range []string{
		own[0] + "Plan here." + own[1] + "\n\n```sh\nmake build\n```\n",
		own[0] + "Plan here." + own[1] + "\n\n    make build\n",
	} {
		h := sandbox(t)
		src := filepath.Join(h, "src/skills")
		skill(t, filepath.Join(src, "writer"), "writer", "Write release notes")
		write(t, filepath.Join(src, "writer/SKILL.md"), text)
		ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))
		var users []string
		SetFileTranslator(func(ctx context.Context, system, user string) (string, bool, error) {
			users = append(users, user)
			return "translated", false, nil
		})
		t.Cleanup(func() { SetFileTranslator(nil) })
		if got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh"); err != nil || got != text {
			t.Errorf("%q: shown %q, %v, want the file as written", text, got, err)
		}
		if len(users) != 0 {
			t.Errorf("%q: asked for %q, want nothing", text, users)
		}
	}
}

// A code block ends at a fence of its own kind, as the page draws it: a
// block opened with tildes holds a line of backticks, and one opened
// with backticks holds a line of tildes. What is inside is code, asked
// for nothing.
func TestSkillFileBlockEndsAtItsOwnFence(t *testing.T) {
	for _, text := range []string{
		"~~~text\n```\nInside the block.\n~~~\n",
		"```\n~~~\ngit status\n```\n",
	} {
		parts := skillFileParts(text)
		if len(parts) != 1 || skillProse(parts[0].text, parts[0].block) {
			t.Errorf("%q is cut into %d parts, the first %v prose, want one part that is code alone", text, len(parts), skillProse(parts[0].text, parts[0].block))
		}
		if got := skillFileShown(t, text, "translated"); got != text {
			t.Errorf("a file holding one code block: %q, want it as written", got)
		}
	}
	// two blocks longer than a part, each closed by a fence of its own
	// kind, then a line: the blocks are asked for nothing, the line is
	text := "```bash\n" + strings.Repeat("echo hi\n", 400) + "```\n\n```\n" + strings.Repeat("~~~\n", 1100) + "```\n\nRun it every day.\n"
	h := sandbox(t)
	src := filepath.Join(h, "src/skills")
	skill(t, filepath.Join(src, "writer"), "writer", "Write release notes")
	write(t, filepath.Join(src, "writer/SKILL.md"), text)
	ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))
	var users []string
	SetFileTranslator(func(ctx context.Context, system, user string) (string, bool, error) {
		users = append(users, user)
		return user, false, nil
	})
	t.Cleanup(func() { SetFileTranslator(nil) })
	parts := skillFileParts(text)
	prose := 0
	for _, p := range parts {
		if skillProse(p.text, p.block) {
			prose++
		}
	}
	if prose != 1 {
		t.Errorf("%d parts have prose, want the last line alone", prose)
	}
	if got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh"); err != nil || got != text {
		t.Fatalf("%q, %v, want the file as written", got, err)
	}
	if len(users) != 1 || users[0] != "\nRun it every day.\n" {
		t.Errorf("asked for %q, want the last line alone, after the blank line before it", users)
	}
}

// A part is never past skillTranslatePart runes, its line feed counted:
// lines that fill a part to its last rune give the last of them to the
// part after, and so does a line as long as a part.
func TestSkillFilePartIsNeverPastTheLimitWithItsLineFeed(t *testing.T) {
	line := strings.Repeat("x", skillTranslatePart)
	for _, text := range []string{
		strings.Repeat("- aaaaaaaaa\n", 250) + "\n" + strings.Repeat("- bbbbbbbbb\n", 20) + "Done at last.\n",
		strings.Repeat("y", skillTranslatePart-1) + "\n" + "Next line.\n",
		line + "\nNext line.\n",
	} {
		parts := skillFileParts(text)
		if joined := strings.Join(texts(parts), ""); joined != text {
			t.Errorf("the parts make %d runes and the file holds %d: cut at %v", len(joined), len(text), sizes(parts))
			continue
		}
		for i, p := range parts {
			if n := utf8.RuneCountInString(p.text); n > skillTranslatePart {
				t.Errorf("part %d of %d has %d runes, want at most %d (sizes %v)", i+1, len(parts), n, skillTranslatePart, sizes(parts))
			}
		}
		if len(parts) < 2 {
			t.Errorf("cut into %d parts, want more than one", len(parts))
		}
	}
	// a file whose one line is as long as a part is that one part
	if parts := skillFileParts(line); len(parts) != 1 || parts[0].text != line {
		t.Errorf("a line as long as a part alone: %d parts of %v runes", len(parts), sizes(parts))
	}
	// through the model: every text asked for is within the limit
	text := strings.Repeat("- aaaaaaaaa\n", 250) + "\n" + strings.Repeat("- bbbbbbbbb\n", 20) + "Done at last.\n"
	h := sandbox(t)
	src := filepath.Join(h, "src/skills")
	skill(t, filepath.Join(src, "writer"), "writer", "Write release notes")
	write(t, filepath.Join(src, "writer/SKILL.md"), text)
	ok(t)(InstallSkills(src, []string{"writer"}, []string{"claude"}))
	var users []string
	SetFileTranslator(func(ctx context.Context, system, user string) (string, bool, error) {
		users = append(users, user)
		return user, false, nil
	})
	t.Cleanup(func() { SetFileTranslator(nil) })
	if got, err := TranslateSkillFile(context.Background(), "writer", "SKILL.md", "zh"); err != nil || got != text {
		t.Fatalf("%q, %v, want the file as written", got, err)
	}
	for i, u := range users {
		if n := utf8.RuneCountInString(u); n > skillTranslatePart {
			t.Errorf("ask %d of %d has %d runes, want at most %d", i+1, len(users), n, skillTranslatePart)
		}
	}
}

// texts and sizes are the parts' texts and their lengths in runes.
func texts(parts []skillPart) []string {
	var out []string
	for _, p := range parts {
		out = append(out, p.text)
	}
	return out
}

func sizes(parts []skillPart) []int {
	var out []int
	for _, p := range parts {
		out = append(out, utf8.RuneCountInString(p.text))
	}
	return out
}

// A part's translation begins where its first line begins and ends
// where its last line ends: the spaces and tabs are the file's layout (a
// nested list item, a hard line break), which a reply trimmed of its
// ends drops.
func TestSkillFileKeepsAPartsIndentation(t *testing.T) {
	if got := skillFileShown(t, "  - Nested item\n    more text", "- Nested item\n    项"); got != "  - Nested item\n    项" {
		t.Errorf("a nested list item: %q, want it to begin with the part's two spaces", got)
	}
	// a part in the middle of a file, its last line ending in a hard
	// line break and a line feed
	if got := skillKeepEnds("Line one  \n", "第一行"); got != "第一行  \n" {
		t.Errorf("a part whose last line ends in a hard line break: %q, want the translation to end with its two spaces and its line feed", got)
	}
	if got := skillFileShown(t, "First line\nSecond line  ", "第一行\n第二行"); got != "第一行\n第二行  " {
		t.Errorf("a file whose last line ends in two spaces: %q, want the translation to end with them", got)
	}
}
