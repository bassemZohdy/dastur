package cli

import "io"

// RunWithStdin is Run with the standard input given. Tests use it to serve
// dastur mcp over pipes, and it exists only in test builds.
func RunWithStdin(stdin io.Reader, args []string, stdout, stderr io.Writer, env func(string) string) int {
	return run(stdin, args, stdout, stderr, env)
}
