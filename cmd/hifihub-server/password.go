package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

// minAdminPassword mirrors the server rule; checking it here turns "密码太短" into a
// local message instead of a round trip that already cost a PBKDF2 derivation.
const minAdminPassword = 12

// readNewPassword obtains the replacement secret. A password is never accepted as a
// command-line argument: arguments land in shell history and in /proc/<pid>/cmdline,
// which any local user can read.
func readNewPassword(source, prompt string) (string, error) {
	switch strings.TrimSpace(source) {
	case "-":
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", err
		}
		return checkPassword(trimSecret(data))
	case "":
		return readSecret(prompt)
	default:
		f, err := os.Open(source)
		if err != nil {
			return "", err
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil {
			return "", err
		}
		if utf8.RuneCountInString(string(data)) > 1024 {
			return "", errors.New("密码文件内容过长")
		}
		return checkPassword(trimSecret(data))
	}
}

// trimSecret removes exactly one trailing newline. A password whose last character
// really is a newline is out of scope: UTF-8 validity and length are checked server
// side, and stripping more would silently change a piped value.
func trimSecret(data []byte) string {
	s := string(data)
	s = strings.TrimSuffix(s, "\n")
	return strings.TrimSuffix(s, "\r")
}

func checkPassword(p string) (string, error) {
	if p == "" {
		return "", errors.New("密码不能为空")
	}
	if !utf8.ValidString(p) {
		return "", errors.New("密码须为有效的 UTF-8 文本")
	}
	if utf8.RuneCountInString(p) > 1024 {
		return "", errors.New("密码最多 1024 字节")
	}
	if utf8.RuneCountInString(p) < minAdminPassword {
		return "", fmt.Errorf("密码至少需要 %d 个字符", minAdminPassword)
	}
	return p, nil
}

// readSecret prompts without echoing when attached to a terminal, and falls back to
// standard input when not, so the same command works interactively and in a script.
func readSecret(prompt string) (string, error) {
	if !isTerminal(os.Stdin) {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", err
		}
		return checkPassword(trimSecret(data))
	}
	fmt.Fprint(os.Stderr, prompt+"（输入不会显示）: ")
	defer fmt.Fprintln(os.Stderr)
	line, err := readLineNoEcho(os.Stdin)
	if err != nil {
		return "", err
	}
	return checkPassword(line)
}

// promptLine reads one visible line, used for the non-secret display name.
func promptLine(prompt string) (string, error) {
	if !isTerminal(os.Stdin) {
		return "", errors.New("非交互环境请用 --name 提供管理员称呼")
	}
	fmt.Fprint(os.Stderr, prompt+": ")
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}
