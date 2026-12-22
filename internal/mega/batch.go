package mega

import (
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yexca/recordtree/internal/domain"
)

var megaWrapper = regexp.MustCompile(`^(?i:mega-(get|login|logout|transfers|whoami)\.bat)$`)

// windowsCommand returns the program and arguments that give MEGAcmd the arguments unchanged.
//
// Windows runs a batch file through cmd.exe, which does not follow the quoting of an argument list:
// an argument can start another command or expand a variable. MEGAcmd's own batch files only forward
// to MEGAclient.exe, so that program runs directly. Any other batch file gets only arguments that
// cmd.exe passes on as they are.
func windowsCommand(executable string, arguments []string) (string, []string, error) {
	// Windows ignores dots and spaces at the end of a file name.
	file := strings.TrimRight(executable, ". ")
	switch strings.ToLower(filepath.Ext(file)) {
	case ".bat", ".cmd":
	default:
		return executable, arguments, nil
	}
	if wrapper := megaWrapper.FindStringSubmatch(filepath.Base(file)); wrapper != nil {
		if client := filepath.Join(filepath.Dir(file), "MEGAclient.exe"); isFile(client) {
			return client, append([]string{strings.ToLower(wrapper[1])}, arguments...), nil
		}
	}
	for _, argument := range arguments {
		if strings.ContainsFunc(argument, isBatchSyntax) {
			// The argument can be a password or a link with its key, so the message leaves it out.
			return "", nil, &domain.ExternalToolError{
				Message: "Refused to run the batch file " + file + ": an argument contains a character that " +
					`cmd.exe would interpret (" % & < > ^ | or a control character). ` +
					"Set the MEGAcmd paths in config/config.toml to the commands in the MEGAcmd installation folder.",
			}
		}
	}
	return executable, arguments, nil
}

// isBatchSyntax reports whether cmd.exe may interpret a character. It leaves "!" alone by default,
// and older MEGA links contain it.
func isBatchSyntax(char rune) bool {
	return char < ' ' || strings.ContainsRune(`"%&<>^|`, char)
}
