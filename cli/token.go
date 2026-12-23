package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/bassemZohdy/dastur/config"
)

// errTokenBothSet is the refusal when the token and its file are both given.
var errTokenBothSet = errors.New(EnvStudioToken + " and " + EnvStudioTokenFile + " are both set; use one")

// tokenVarsBothSet reports whether the token and the token file are both set.
func tokenVarsBothSet(env func(string) string) bool {
	return env(EnvStudioToken) != "" && env(config.CLIEnvStudioTokenFile) != ""
}

// studioToken returns the token the command line sends to Studio. It is
// DASTUR_CLI_STUDIO_TOKEN, or the content of the file that
// DASTUR_CLI_STUDIO_TOKEN_FILE names without its trailing line ending. The
// file is read again on every call, so a rotated token is used at once. A
// variable set to the empty string counts as unset, because the environment
// function cannot tell the two apart.
//
// Setting both forms is an error, because the command line could not tell
// which one is current. An error names the variable and the file, never the
// token or the content of the file.
func studioToken(env func(string) string) (string, error) {
	if tokenVarsBothSet(env) {
		return "", errTokenBothSet
	}
	value := env(EnvStudioToken)
	file := env(config.CLIEnvStudioTokenFile)
	if file == "" {
		return value, nil
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("%s: cannot read the token file %s: %w", config.CLIEnvStudioTokenFile, file, err)
	}
	// Only the line ending is removed: a token file written by an editor or a
	// secret manager ends with a newline, and the token itself has none.
	token := strings.TrimRight(string(raw), "\r\n")
	if token == "" {
		return "", fmt.Errorf("%s: the token file %s is empty", config.CLIEnvStudioTokenFile, file)
	}
	return token, nil
}
