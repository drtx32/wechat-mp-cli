package cmd

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/fatecannotbealtered/wechat-mp-cli/internal/config"
	"github.com/fatecannotbealtered/wechat-mp-cli/internal/mpapi"
	"github.com/fatecannotbealtered/wechat-mp-cli/internal/output"
	"golang.org/x/term"
)

// Interactive helpers for the guided sign-in.
//
// Two rules drive everything here:
//
//   - A non-interactive caller (an agent, an MCP server, a CI job) never
//     prompts and never opens a browser. stdinIsTerminal gates every prompt.
//   - Opening a browser and writing the clipboard are user-controlled: both
//     need an explicit "yes", and both degrade to a printed instruction when
//     the helper program is missing.

// authInput is the interactive input of the guided sign-in: the text stream
// the prompts read and, when it is a terminal, the file the secret is read
// from with the echo disabled.
type authInput struct {
	reader *bufio.Reader
	file   *os.File
}

// newAuthInput wraps a reader and remembers the terminal file behind it, if
// there is one.
func newAuthInput(r io.Reader) *authInput {
	in := &authInput{reader: bufio.NewReader(r)}
	if file, ok := r.(*os.File); ok {
		in.file = file
	}
	return in
}

// stdin is the interactive input. It is a variable so the guided flow can be
// driven without a terminal. A single buffered reader is shared by every
// prompt: creating one per prompt would drop the bytes the first read had
// buffered ahead.
var stdin = newAuthInput(os.Stdin)

// openBrowserFunc and copyToClipboardFunc are the side-effecting helpers of
// the guided flow. They are variables so the flow can be exercised without a
// desktop session.
var (
	openBrowserFunc     = openBrowser
	copyToClipboardFunc = copyToClipboard
)

// stdinIsTerminal reports whether the interactive input is attached to a
// terminal.
func stdinIsTerminal() (bool, error) {
	if stdin.file == nil {
		return false, nil
	}
	return term.IsTerminal(int(stdin.file.Fd())), nil
}

// promptAlias asks for the local alias of the account, offering the aliases
// that are already configured.
func promptAlias(cfg *config.Config) (string, error) {
	var existing []string
	for _, account := range cfg.Accounts {
		existing = append(existing, account.Alias)
	}
	if len(existing) > 0 {
		output.Error("Configured accounts: %s", strings.Join(existing, ", "))
		output.Error("Enter an existing alias to replace its credential, or a new name to add one.")
	} else {
		output.Error("No account is configured yet. Enter a name for this account (for example: prod).")
	}
	alias, err := promptLine("Account alias", "")
	if err != nil {
		return "", err
	}
	if alias == "" {
		return "", fail(ExitBadArgs, output.ErrValidation, "an account alias is required", false)
	}
	return alias, nil
}

// promptLine reads one line from the interactive input.
func promptLine(label, defaultValue string) (string, error) {
	if defaultValue != "" {
		output.Error("%s [%s]:", label, defaultValue)
	} else {
		output.Error("%s:", label)
	}
	value, err := readLine()
	if err != nil {
		return "", fail(ExitInterrupted, output.ErrInterrupted, "input cancelled", true)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		value = defaultValue
	}
	return value, nil
}

// promptSecret reads a secret from the terminal with the echo disabled. The
// value is never echoed, logged, or included in any command output.
func promptSecret(label string) (string, error) {
	output.Error("%s:", label)
	if stdin.file == nil {
		return "", fail(ExitBadArgs, output.ErrUsage, "the AppSecret cannot be read without a terminal; use --secret-env instead", false)
	}
	fd := int(stdin.file.Fd())
	if !term.IsTerminal(fd) {
		return "", fail(ExitBadArgs, output.ErrUsage, "the AppSecret cannot be read without a terminal; use --secret-env instead", false)
	}
	raw, err := term.ReadPassword(fd)
	if err != nil {
		return "", fail(ExitBadArgs, output.ErrUsage, "reading the AppSecret failed; use --secret-env instead", false)
	}
	output.Error("")
	value := strings.TrimSpace(string(raw))
	if value == "" {
		return "", fail(ExitBadArgs, output.ErrValidation, "the AppSecret is required", false)
	}
	return value, nil
}

// readLine reads a single line from the interactive input. A closed pipe or
// Ctrl-D is reported as an error, which the callers turn into a cancellation.
func readLine() (string, error) {
	line, err := stdin.reader.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// guideConsole prints the console walkthrough and, when the operator agrees,
// opens the WeChat console in the default browser. Failing to open a browser
// is never fatal: the URL is printed either way.
func guideConsole(allowBrowser bool) {
	output.Error("")
	output.Error("  WeChat has no OAuth or device-code flow, so the credential is copied from the console:")
	output.Error("    1. Open %s", mpapi.ConsoleURL)
	output.Error("    2. 我的业务与服务 -> select the 公众号 -> 基本配置")
	output.Error("    3. Copy the AppID and the AppSecret (resetting the secret is NOT required)")
	output.Error("")
	if allowBrowser {
		open, _ := confirmPrompt("Open the console in your browser now? [y/N]")
		if open {
			if err := openBrowserFunc(mpapi.ConsoleURL); err != nil {
				output.Error("  Could not open a browser automatically: %v", err)
				output.Error("  Open this URL manually: %s", mpapi.ConsoleURL)
			}
		}
	}
	output.Error("")
}

// confirmPrompt asks a yes/no question. Anything other than "y"/"yes" is a
// no, so an accidental keystroke never triggers a side effect.
func confirmPrompt(question string) (bool, error) {
	output.Error("%s", question)
	answer, err := readLine()
	if err != nil {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

// openBrowser opens a URL with the platform's default handler.
func openBrowser(target string) error {
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name = "open"
		args = []string{target}
	case "windows":
		name = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", target}
	default:
		name = "xdg-open"
		args = []string{target}
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return fmt.Errorf("%s is not available on this system", name)
	}
	cmd := exec.Command(path, args...)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return err
	}
	// The browser outlives this process; do not wait for it, but reap it when
	// it exits so it does not become a zombie.
	go func() { _ = cmd.Wait() }()
	return nil
}

// copyToClipboard writes text to the system clipboard using whichever helper
// the platform provides. It reports which helper worked.
func copyToClipboard(text string) (string, error) {
	candidates := [][]string{
		{"pbcopy"},
		{"xclip", "-selection", "clipboard"},
		{"xsel", "--clipboard", "--input"},
		{"clip"},
	}
	var lastErr error
	for _, candidate := range candidates {
		path, err := exec.LookPath(candidate[0])
		if err != nil {
			lastErr = fmt.Errorf("%s is not available", candidate[0])
			continue
		}
		cmd := exec.Command(path, candidate[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err != nil {
			lastErr = err
			continue
		}
		return candidate[0], nil
	}
	if lastErr == nil {
		lastErr = errors.New("no clipboard helper is available")
	}
	return "", lastErr
}
