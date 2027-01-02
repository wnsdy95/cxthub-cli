package domain

import (
	"slices"
	"strings"
	"unicode"
)

// This file is the same in the backend and in the CLI, which reads and gives
// the summaries a coding tool writes of a conversation by the same rules. A
// parity test holds both copies together.

// summaryKeptSectionPrefixes start the titles of the sections Claude Code is
// asked to write a summary in, beside those another session is not given, in
// lower case.
var summaryKeptSectionPrefixes = []string{
	"key technical concepts",
	"files and code",
	"errors and fixes",
	"problem solving",
	"work completed",
	"context for continuing work",
}

// summaryNoticeBytes bounds how far into a text the line that opens a summary
// is looked for, below the notices a tool puts above it.
const summaryNoticeBytes = 4096

// summaryOpening answers where the line that opens a coding tool's summary
// begins in a text, or -1 when the text is none. It begins the text, or stands
// below notices of the tool's: tags with nothing or only a notice between
// them, each followed by lines about it or by none, as Claude Code marks a
// summary that may restate what other people wrote. A text that only holds
// such a summary, inside a tag that is still open there (a pasted text,
// another agent's message), is none.
func summaryOpening(text string, openers []string) int {
	trimmed := leftTrimmedText(text)
	at := len(text) - len(trimmed)
	if startsWithAny(trimmed, openers) {
		return at
	}
	if !strings.HasPrefix(trimmed, "<") {
		return -1
	}
	for line := 0; line < summaryNoticeBytes; {
		next := strings.IndexByte(trimmed[line:], '\n')
		if next < 0 {
			return -1
		}
		if line += next + 1; startsWithAny(trimmed[line:], openers) {
			if !tagsClosed(trimmed[:line]) {
				return -1
			}
			return at + line
		}
	}
	return -1
}

// tagsClosed reports whether each tag that begins a line of a text is closed in
// it, by itself or by its closing tag.
func tagsClosed(text string) bool {
	for text != "" {
		line, rest, _ := strings.Cut(text, "\n")
		name, tagged := strings.CutPrefix(line, "<")
		if end := strings.IndexAny(name, " />\t\r"); end >= 0 {
			name = name[:end]
		}
		if tag, _, _ := strings.Cut(line, ">"); tagged && name != "" && !strings.HasSuffix(tag, "/") {
			_, after, closed := strings.Cut(text, "</"+name+">")
			if !closed {
				return false
			}
			_, rest, _ = strings.Cut(after, "\n")
		}
		text = rest
	}
	return true
}

// withoutSummaryNotices drops what a coding tool put above the line that opens
// its summary (summaryOpening).
func withoutSummaryNotices(text string, openers []string) string {
	return text[max(summaryOpening(text, openers), 0):]
}

// summarySectionLine is a line that may begin a numbered section of a summary:
// "7. Pending Tasks:", with or without the signs of a Markdown heading or of
// bold text around it.
type summarySectionLine struct {
	// depth is how deep it stands as a heading: the number signs of a Markdown
	// one, and more for a bold line and for a plain one.
	depth, indent, number int
	// title is in lower case, without the signs, the ':' and the spaces
	// around it.
	title string
}

const summaryBoldDepth, summaryPlainDepth = 7, 8

// readSummarySectionLine reads such a line. One indented more than 3 spaces is
// none.
func readSummarySectionLine(line string) (summarySectionLine, bool) {
	line = strings.TrimRight(line, "\r\n")
	rest := strings.TrimLeft(line, " ")
	read := summarySectionLine{depth: summaryPlainDepth, indent: len(line) - len(rest)}
	if read.indent > 3 {
		return summarySectionLine{}, false
	}
	if signs := len(rest) - len(strings.TrimLeft(rest, "#")); signs > 0 {
		if signs > 6 || !strings.HasPrefix(rest[signs:], " ") {
			return summarySectionLine{}, false
		}
		read.depth, rest = signs, strings.TrimLeft(rest[signs:], " ")
	}
	if bold, ok := strings.CutPrefix(rest, "**"); ok {
		read.depth, rest = min(read.depth, summaryBoldDepth), bold
	}
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits == 0 || digits > 9 || rest[0] == '0' || !strings.HasPrefix(rest[digits:], ".") {
		return summarySectionLine{}, false
	}
	for _, digit := range rest[:digits] {
		read.number = read.number*10 + int(digit-'0')
	}
	title := strings.TrimPrefix(rest[digits+1:], "**")
	if !strings.HasPrefix(title, " ") || strings.TrimSpace(title) == "" {
		return summarySectionLine{}, false
	}
	read.title = strings.ToLower(strings.Trim(strings.TrimSpace(title), "*#: "))
	return read, true
}

// summarySection is where a numbered section begins among the lines of a
// summary, and its title as readSummarySectionLine gives it. One without a
// title is where the section before it ends and none begins: at the digest of a
// CLI, or at the line that opens another summary.
type summarySection struct {
	line  int
	title string
}

// summarySections finds the numbered sections of a summary. A list inside a
// section has numbers as well, and a person's request that is quoted in one
// may be written in sections of its own, so what begins a section is decided
// like this:
//
//   - a line that stands deeper than the section it is in, as a heading or by
//     its indent, begins none;
//   - in a section with a title the tool is asked for (knownSummarySection), only
//     another such title begins one, or the next number, where no number of
//     that depth stands between and the sections after it go on from there;
//   - in any other section, every other numbered line begins one.
func summarySections(lines []string) []summarySection {
	type candidate struct {
		summarySectionLine
		line     int
		known    bool
		boundary bool
	}
	var candidates []candidate
	for index, line := range lines {
		if read, ok := readSummarySectionLine(line); ok {
			candidates = append(candidates, candidate{summarySectionLine: read, line: index, known: knownSummarySection(read.title)})
		} else if summaryPartBoundary(strings.TrimSpace(line)) {
			candidates = append(candidates, candidate{line: index, boundary: true})
		}
	}
	// following is the number of the next section with a known title after
	// each candidate, or 0.
	following := make([]int, len(candidates))
	for index := len(candidates) - 2; index >= 0; index-- {
		switch next := candidates[index+1]; {
		case next.boundary:
		case next.known:
			following[index] = next.number
		default:
			following[index] = following[index+1]
		}
	}
	var sections []summarySection
	var in *candidate
	listed := false
	for index := range candidates {
		one := &candidates[index]
		if one.boundary {
			sections, in = append(sections, summarySection{line: one.line}), nil
			continue
		}
		if in != nil {
			if one.depth > in.depth || one.depth == in.depth && one.indent > in.indent {
				continue
			}
			goesOn := !listed && one.number == in.number+1 && (following[index] == 0 || following[index] > one.number)
			if in.known && !one.known && !goesOn {
				listed = true
				continue
			}
		}
		sections, in, listed = append(sections, summarySection{line: one.line, title: one.title}), one, false
	}
	return sections
}

// withoutSummarySections drops the numbered sections of a summary whose title
// drop accepts, with every line nested in them, numbered or not. The blank line
// that set the part after them apart, if it went with a dropped section, is put
// back.
func withoutSummarySections(summary string, drop func(title string) bool) string {
	if summary == "" {
		return ""
	}
	lines := strings.SplitAfter(summary, "\n")
	sections := summarySections(lines)
	out := make([]string, 0, len(lines))
	skipping := false
	for index, line := range lines {
		if len(sections) > 0 && sections[0].line == index {
			if sections[0].title == "" && skipping && len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
				out = append(out, "\n")
			}
			skipping, sections = sections[0].title != "" && drop(sections[0].title), sections[1:]
		}
		if !skipping {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, ""))
}

// summaryHeadingLine reads a heading at the left margin of a summary that is not
// written in numbered sections: how deep it is, as summarySectionLine says, and
// its title in lower case without its number and the signs around it. The depth
// is 0 for any other line.
func summaryHeadingLine(line string) (depth int, title string) {
	if !atLeftMargin(line) {
		return 0, ""
	}
	if read, ok := readSummarySectionLine(line); ok {
		return read.depth, read.title
	}
	line = strings.TrimSpace(line)
	signs := len(line) - len(strings.TrimLeft(line, "#"))
	switch {
	case signs > 0 && signs <= 6 && strings.HasPrefix(line[signs:], " "):
		depth = signs
	case len(line) > 4 && strings.HasPrefix(line, "**") && strings.HasSuffix(strings.TrimRight(line, ":"), "**"):
		depth = summaryBoldDepth
	default:
		return 0, ""
	}
	return depth, strings.ToLower(strings.Trim(line, "*#: "))
}

// MemoryExcerpt shortens a tool's memory to at most room characters. It is
// written in numbered sections, and the last ones say as much as the first, so
// each of them keeps its beginning: the short ones whole, and the long ones as
// much as each other. It says whether anything was left out.
func MemoryExcerpt(text string, room int) (string, bool) {
	if len([]rune(text)) <= room {
		return text, false
	}
	var sections [][]rune
	lines, from := strings.SplitAfter(text, "\n"), 0
	for _, section := range append(summarySections(lines), summarySection{line: len(lines)}) {
		if whole := strings.TrimRight(strings.Join(lines[from:section.line], ""), " \t\r\n"); whole != "" {
			sections = append(sections, []rune(whole))
		}
		from = section.line
	}
	// Two line breaks stand between two sections.
	left := room - 2*(len(sections)-1)
	if left < len(sections) {
		return clippedRunes([]rune(text), room), true
	}
	order := make([]int, len(sections))
	for index := range order {
		order[index] = index
	}
	slices.SortStableFunc(order, func(a, b int) int { return len(sections[a]) - len(sections[b]) })
	kept := make([]string, len(sections))
	for done, index := range order {
		share := left / (len(sections) - done)
		if len(sections[index]) > share {
			kept[index] = clippedRunes(sections[index], share)
			left -= share
			continue
		}
		kept[index] = string(sections[index])
		left -= len(sections[index])
	}
	return strings.Join(kept, "\n\n"), true
}

// clippedRunes returns the beginning of a text that is longer than room, with
// a sign that it goes on: up to the end of a line or a word where one ends in
// the last third.
func clippedRunes(text []rune, room int) string {
	if room < 2 {
		return string(text[:max(room, 0)])
	}
	end := room - 2
	for _, ends := range []func(rune) bool{func(r rune) bool { return r == '\n' }, unicode.IsSpace} {
		at := end
		for at > end*2/3 && !ends(text[at]) {
			at--
		}
		if at > end*2/3 {
			end = at
			break
		}
	}
	return strings.TrimRightFunc(string(text[:end]), unicode.IsSpace) + " …"
}
