package readline

import (
	"fmt"
	"strings"
	"testing"
)

// This file tests the rule that keeps a redraw inside its own lines.
//
// readline redraws the prompt and the whole input line on every
// keystroke: it erases the previous drawing, prints the new one, and
// moves the cursor back to the insertion point. The erase climbs the
// rows idxLine reports and clears from there to the bottom of the
// screen. If the previous redraw left the cursor above that row, the
// erase begins above the prompt and destroys output that was already
// on the screen.

// screen is a terminal that records what a redraw puts on screen.
//
// It models the grid of cells, the cursor, erasing to the end of the
// display, and deferred wrap. Only the sequences that readline emits
// are modeled, and anything else is recorded and reported by
// checkModeled.
//
// The behavior of each sequence follows the xterm control sequence
// reference and the VT510 manual. Reverse wraparound is assumed to
// be off, which is the default. With it enabled, cursor back moves
// to the previous row and these tests pass even against code that
// has the bug.
type screen struct {
	w, h, row, col int
	cells          [][]rune

	// wrapPending reports whether the last column has been
	// written and the move to the next row is still owed.
	wrapPending bool

	// unmodeled holds the first thing the model could not represent.
	unmodeled string
}

// newScreen returns a blank screen w columns wide and h rows tall,
// with the cursor at the top left.
func newScreen(w, h int) *screen {
	s := &screen{w: w, h: h, cells: make([][]rune, h)}
	for i := range s.cells {
		s.cells[i] = []rune(strings.Repeat(" ", w))
	}
	return s
}

// blank erases columns lo through hi of the given row.
func (s *screen) blank(row, lo, hi int) {
	for c := lo; c <= hi; c++ {
		s.cells[row][c] = ' '
	}
}

// clamp returns v limited to the range lo through hi inclusive.
func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// unsupportedf records the first thing the model cannot represent.
//
// It does not panic. Write is reached from inside readline, and a
// panic there would end the whole test binary and skip unrelated
// subtests.
func (s *screen) unsupportedf(format string, a ...interface{}) {
	if s.unmodeled == "" {
		s.unmodeled = fmt.Sprintf(format, a...)
	}
}

// wideTail fills the right-hand cell of a double-width rune.
const wideTail = 0

// line returns the text of row with trailing spaces removed.
func (s *screen) line(row int) string {
	var b strings.Builder
	for _, c := range s.cells[row] {
		if c != wideTail {
			b.WriteRune(c)
		}
	}
	return strings.TrimRight(b.String(), " ")
}

// lineFeed moves the cursor down one row and leaves the column alone.
//
// Output past the bottom row is recorded as unsupported rather than
// scrolled. The tests are sized so that it does not arise.
func (s *screen) lineFeed() {
	if s.row++; s.row == s.h {
		s.unsupportedf("output ran past the bottom row")
		s.row = s.h - 1
	}
}

// put writes r at the cursor and advances one column, or two for a
// double-width rune.
//
// A wrap owed by an earlier write is taken first. A double-width rune
// that does not fit in the last column wraps before it is written.
// Writing into the last column owes a wrap rather than taking it.
func (s *screen) put(r rune) {
	if s.wrapPending {
		s.lineFeed()
		s.col, s.wrapPending = 0, false
	}
	if runes.Width(r) == 2 {
		if s.col == s.w-1 {
			s.blank(s.row, s.col, s.col)
			s.lineFeed()
			s.col = 0
		}
		s.cells[s.row][s.col] = r
		s.col++
		r = wideTail
	}
	s.cells[s.row][s.col] = r
	if s.col++; s.col == s.w {
		s.col, s.wrapPending = s.w-1, true
	}
}

// Write applies the bytes of p to the screen and returns len(p).
//
// The error is always nil, because RuneBuffer discards the error
// from its writer.
func (s *screen) Write(p []byte) (int, error) {
	rs := []rune(string(p))
	for i := 0; i < len(rs); i++ {
		switch r := rs[i]; r {
		case '\r':
			s.col, s.wrapPending = 0, false
		case '\n':
			s.lineFeed()
			s.wrapPending = false
		case '\b':
			// Backspace cancels an owed wrap and stops at zero.
			s.col, s.wrapPending = clamp(s.col-1, 0, s.w-1), false
		case 0x1b:
			i += s.csi(rs[i:])
		default:
			if r < ' ' {
				s.unsupportedf("unmodeled control byte %q", r)
				break
			}
			s.put(r)
		}
	}
	return len(p), nil
}

// csi applies one control sequence at the front of rs and returns
// the number of runes to skip past the leading escape.
//
// An omitted parameter is held as -1 and treated as an explicit
// zero, which is what the specs require.
func (s *screen) csi(rs []rune) int {
	if len(rs) < 2 || rs[1] != '[' {
		s.unsupportedf("expected a sequence, got %q", string(rs))
		return 0
	}
	ps, end := -1, 2
	for ; end < len(rs) && rs[end] >= '0' && rs[end] <= '9'; end++ {
		if ps < 0 {
			ps = 0
		}
		ps = ps*10 + int(rs[end]-'0')
	}
	if end == len(rs) {
		s.unsupportedf("truncated sequence %q", string(rs))
		return len(rs) - 1
	}
	n := ps
	if n < 1 {
		n = 1
	}
	switch final := rs[end]; final {
	case 'A': // cursor up
		s.row, s.wrapPending = clamp(s.row-n, 0, s.h-1), false
	case 'C': // cursor forward
		s.col, s.wrapPending = clamp(s.col+n, 0, s.w-1), false
	case 'D': // cursor back
		s.col, s.wrapPending = clamp(s.col-n, 0, s.w-1), false
	case 'J': // erase in display, from the cursor to the display end
		if ps > 0 {
			s.unsupportedf("unsupported erase display %d", ps)
			break
		}
		s.blank(s.row, s.col, s.w-1)
		for r := s.row + 1; r < s.h; r++ {
			s.blank(r, 0, s.w-1)
		}
		s.wrapPending = false
	case 'K': // erase in line, to the right unless ps says otherwise
		// Older readline releases clear with the whole row form, so
		// the model needs it to run against them at all.
		lo, hi := s.col, s.w-1
		switch {
		case ps == 1:
			lo, hi = 0, s.col
		case ps == 2:
			lo = 0
		case ps > 2:
			s.unsupportedf("unsupported erase line %d", ps)
			return end
		}
		s.blank(s.row, lo, hi)
		s.wrapPending = false
	case 'm': // select graphic rendition
		// Alone among these, it leaves an owed wrap in place.
	default:
		s.unsupportedf("unsupported final byte %q", string(final))
	}
	return end
}

// newTestBuffer returns a RuneBuffer that draws on s with the given
// prompt and terminal width.
func newTestBuffer(s *screen, prompt string, width int) *RuneBuffer {
	cfg := &Config{ForceUseInteractive: true, Painter: &defaultPainter{}}
	return NewRuneBuffer(s, prompt, cfg, width)
}

// priorText returns the text standing in for output that was already
// on the given row before the prompt was drawn.
func priorText(row int) string {
	return fmt.Sprintf("PRIOR-%02d", row)
}

// screenWithPriorOutput returns a screen whose rows above promptRow
// hold identifiable earlier output.
//
// The cursor starts at the beginning of the prompt row.
func screenWithPriorOutput(width, height, promptRow int) *screen {
	s := newScreen(width, height)
	for r := 0; r < promptRow; r++ {
		want := []rune(priorText(r))
		if copy(s.cells[r], want) < len(want) {
			s.unsupportedf("screen too narrow for the fixture")
		}
	}
	s.row = promptRow
	return s
}

// checkModeled fails the test if the screen met something outside
// its model.
func checkModeled(t *testing.T, s *screen) {
	t.Helper()
	if s.unmodeled != "" {
		t.Fatalf("terminal model: %s", s.unmodeled)
	}
}

// checkPriorOutput fails the test if a redraw destroyed any output
// above the prompt.
//
// The input argument names the case under test so that a failure
// identifies the values that produced it.
func checkPriorOutput(t *testing.T, s *screen, promptRow int,
	input string) {
	t.Helper()
	for r := 0; r < promptRow; r++ {
		if got, want := s.line(r), priorText(r); got != want {
			t.Errorf("%s: row %d (%d above the prompt): got "+
				"%q, want %q", input, r, promptRow-r, got, want)
		}
	}
}

// TestRedrawDoesNotDestroyPriorOutput checks that editing a line
// leaves the output above the prompt untouched.
//
// The trigger is a prompt at least as wide as the terminal, which
// makes getBackspaceSequence and isInLineEdge disagree about the
// wrap boundary at the end of the buffer. The cursor then leaves a
// row it never entered and ends up above the prompt.
func TestRedrawDoesNotDestroyPriorOutput(t *testing.T) {
	// See https://github.com/dolthub/dolt/issues/5824
	const prompt = "standard_charge_files> "
	cases := map[string]struct{ width, typed int }{
		"width 16 query on one line": {16, 5},
		"width 16 query wraps":       {16, 17},
		"width 20 query on one line": {20, 5},
		"width 20 query wraps":       {20, 17},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			const height, promptRow = 24, 12
			const pasted = 13
			s := screenWithPriorOutput(tc.width, height, promptRow)
			rb := newTestBuffer(s, prompt, tc.width)

			// A paste arrives one rune at a time, so every rune
			// of it causes a redraw.
			rb.WriteRunes([]rune(strings.Repeat("q", tc.typed)))
			rb.MoveBackward()
			for i := 0; i < pasted; i++ {
				rb.WriteRune('u')
			}

			checkModeled(t, s)
			checkPriorOutput(t, s, promptRow, fmt.Sprintf(
				"width=%d promptLen=%d typed=%d pasted=%d",
				tc.width, len(prompt), tc.typed, pasted))
		})
	}
}

// TestRedrawLeavesCursorOnIdxLine checks the rule described at the
// top of this file.
//
// It reads the cursor straight after a redraw rather than waiting
// for a second redraw to turn a broken rule into visible damage.
func TestRedrawLeavesCursorOnIdxLine(t *testing.T) {
	cases := map[string]struct{ width, promptLen, bufLen, idx int }{
		"buffer wraps once":    {20, 5, 30, 3},
		"buffer wraps twice":   {20, 5, 50, 3},
		"cursor on last line":  {20, 5, 30, 25},
		"cursor on wrap edge":  {20, 5, 30, 15},
		"cursor at buffer end": {20, 5, 30, 30},

		// The space output writes at a line boundary takes the
		// owed wrap, so the cursor starts on the next row.
		"exact fill cursor at start":   {20, 0, 20, 0},
		"exact fill cursor mid buffer": {20, 5, 15, 3},
		"exact fill two lines":         {20, 0, 40, 7},
		"exact fill cursor near end":   {20, 2, 18, 9},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if isWindows && (tc.promptLen+tc.bufLen)%tc.width == 0 {
				t.Skip("isInLineEdge is hard-false on " +
					"Windows, so output writes no \" \\b\" " +
					"and this row change cannot happen")
			}
			const height, promptRow = 40, 5
			s := newScreen(tc.width, height)
			s.row = promptRow

			prompt := strings.Repeat("p", tc.promptLen)
			rb := newTestBuffer(s, prompt, tc.width)
			rb.buf = []rune(strings.Repeat("x", tc.bufLen))
			rb.idx = tc.idx
			rb.print()

			checkModeled(t, s)
			row, col := s.row-promptRow, s.col
			wantRow := rb.idxLine(tc.width)
			wantCol := (tc.promptLen + tc.idx) % tc.width
			if row != wantRow || col != wantCol {
				t.Errorf("print(width=%d promptLen=%d "+
					"bufLen=%d idx=%d): cursor at row %d "+
					"below the prompt, column %d; want "+
					"row %d (idxLine), column %d",
					tc.width, tc.promptLen, tc.bufLen,
					tc.idx, row, col, wantRow, wantCol)
			}
		})
	}
}

// wideCursorPosition returns the row, counted from the start of the
// prompt, and the column at which a terminal draws the rune after n
// double-width runes that follow a prompt of promptLen columns.
func wideCursorPosition(width, promptLen, n int) (row, col int) {
	row, col = promptLen/width, promptLen%width
	for i := 0; i < n; i++ {
		if col+2 > width {
			row, col = row+1, 0
		}
		if col += 2; col == width {
			row, col = row+1, 0
		}
	}
	if col+2 > width {
		row, col = row+1, 0
	}
	return row, col
}

// TestRedrawPlacesCursorAmongWideRunes checks the cursor after a
// redraw of a line of double-width runes, including a row whose last
// column is left blank because the next rune does not fit.
func TestRedrawPlacesCursorAmongWideRunes(t *testing.T) {
	cases := map[string]struct{ width, promptLen, n, idx int }{
		"one line":                   {20, 2, 5, 2},
		"wraps cursor on first line": {20, 2, 15, 3},
		"wraps cursor on last line":  {20, 2, 15, 13},
		"exact fill":                 {20, 2, 9, 4},
		"blank last column first":    {20, 3, 15, 3},
		"blank last column last":     {20, 3, 15, 13},
		"cursor on wrapped rune":     {20, 3, 15, 8},
		"prompt wider than terminal": {16, 23, 10, 2},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if _, endCol := wideCursorPosition(tc.width,
				tc.promptLen, tc.n); isWindows && endCol == 0 {
				t.Skip("isInLineEdge is hard-false on " +
					"Windows, so output writes no \" \\b\"")
			}
			const promptRow = 5
			s := newScreen(tc.width, 40)
			s.row = promptRow

			prompt := strings.Repeat("p", tc.promptLen)
			rb := newTestBuffer(s, prompt, tc.width)
			rb.buf = []rune(strings.Repeat("\u4e2d", tc.n))
			rb.idx = tc.idx
			rb.print()

			checkModeled(t, s)
			row, col := s.row-promptRow, s.col
			wantRow, wantCol := wideCursorPosition(tc.width,
				tc.promptLen, tc.idx)
			if row != wantRow || col != wantCol ||
				rb.idxLine(tc.width) != wantRow {
				t.Errorf("print(width=%d promptLen=%d n=%d "+
					"idx=%d): cursor at row %d column %d, "+
					"idxLine %d; want row %d column %d",
					tc.width, tc.promptLen, tc.n, tc.idx, row,
					col, rb.idxLine(tc.width), wantRow, wantCol)
			}
		})
	}
}

// TestEditingWideRunesKeepsPriorOutput edits the middle of a wrapped
// line of double-width runes and checks the output above the prompt.
func TestEditingWideRunesKeepsPriorOutput(t *testing.T) {
	for _, prompt := range []string{"> ", ">> "} {
		t.Run(prompt, func(t *testing.T) {
			const width, height, promptRow = 20, 24, 12
			s := screenWithPriorOutput(width, height, promptRow)
			rb := newTestBuffer(s, prompt, width)
			rb.WriteRunes([]rune(strings.Repeat("\u4e2d", 15)))
			rb.MoveBackward()
			rb.MoveBackward()
			rb.WriteRune('a')
			rb.WriteRune('\u4e2d')

			checkModeled(t, s)
			checkPriorOutput(t, s, promptRow,
				fmt.Sprintf("prompt=%q", prompt))
		})
	}
}

// TestRedrawKeepsWidePromptInPlace checks that a prompt wider than the
// terminal is redrawn over itself rather than below a stale copy, also
// once the buffer is empty again.
func TestRedrawKeepsWidePromptInPlace(t *testing.T) {
	const prompt = "standard_charge_files> "
	const width, height, promptRow = 16, 24, 12
	s := screenWithPriorOutput(width, height, promptRow)
	rb := newTestBuffer(s, prompt, width)
	rb.WriteRunes([]rune("select"))
	for i := 0; i < len("select"); i++ {
		rb.Backspace()
	}
	rb.WriteRune('x')

	checkModeled(t, s)
	checkPriorOutput(t, s, promptRow, "prompt wider than terminal")
	want := []string{"standard_charge_", "files> x", ""}
	for i, w := range want {
		if got := s.line(promptRow + i); got != w {
			t.Errorf("row %d below the prompt: got %q, want %q",
				i, got, w)
		}
	}
}

// TestNewLineStartsBelowPreviousLine checks that the first redraw of
// a new line does not climb into the line before it.
func TestNewLineStartsBelowPreviousLine(t *testing.T) {
	const prompt = "standard_charge_files> "
	const width, height, promptRow = 16, 24, 12
	s := screenWithPriorOutput(width, height, promptRow)
	rb := newTestBuffer(s, prompt, width)
	rb.WriteRunes([]rune("select 1;\n"))
	rb.Reset()
	rb.Refresh(nil)

	checkModeled(t, s)
	want := []string{"standard_charge_", "files> select 1;",
		"standard_charge_", "files>"}
	for i, w := range want {
		if got := s.line(promptRow + i); got != w {
			t.Errorf("row %d below the prompt: got %q, want %q",
				i, got, w)
		}
	}
}
