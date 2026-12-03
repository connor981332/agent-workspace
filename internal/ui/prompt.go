package ui

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
)

// Interactive reports whether in is a terminal, where a person can answer a question.
func Interactive(in io.Reader) bool { return Terminal(in) }

// Terminal reports whether a stream, an io.Reader or an io.Writer, is a file on a terminal. It is
// the one terminal check outside this package's own rendering.
func Terminal(stream any) bool {
	f, ok := stream.(*os.File)
	return ok && IsTerminal(f)
}

// Ask prints question to out, followed by a space, and returns the line read from in, trimmed. It
// returns "" when nothing can be read. A caller asks only where Interactive(in) holds.
func Ask(in io.Reader, out io.Writer, question string) string {
	fmt.Fprint(NewOut(out), question+" ")
	line, _ := bufio.NewReader(in).ReadString('\n')
	return strings.TrimSpace(line)
}

// Confirm asks a yes-or-no question, saying that no is the default, and reports whether the answer
// was y or yes, in any case. Anything else, an empty line or no answer at all, is no.
func Confirm(in io.Reader, out io.Writer, question string) bool {
	a := Ask(in, out, question+" [y/N]")
	return strings.EqualFold(a, "y") || strings.EqualFold(a, "yes")
}
