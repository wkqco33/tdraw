// Package remote는 SSH 원격 이미지 경로 파싱 및 스트리밍 로딩 기능을 제공한다.
package remote

import (
	"fmt"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"unicode"
)

// Target은 SSH 원격 파일의 접속 정보와 경로를 나타낸다.
type Target struct {
	User string
	Host string
	Port string
	Path string
}

// Address는 SSH CLI에 전달할 대상 주소([user@]host)를 반환한다.
func (t Target) Address() string {
	if t.User != "" {
		return t.User + "@" + t.Host
	}
	return t.Host
}

// DisplayName은 메타데이터나 에러 메시지에 표시할 짧은 이름(host:basename)을 반환한다.
func (t Target) DisplayName() string {
	return t.Host + ":" + path.Base(t.Path)
}

// Ext는 원격 POSIX 경로의 파일 확장자를 반환한다.
func (t Target) Ext() string {
	return path.Ext(t.Path)
}

// ParseTarget은 입력 인자가 원격 SSH 대상인지 판별하고 파싱한다.
// 로컬 경로나 표준 입력("-")이면 (Target{}, false, nil)을 반환하고,
// 원격 대상이면 (target, true, nil), 잘못된 원격 형식이면 에러를 반환한다.
func ParseTarget(arg string) (Target, bool, error) {
	if arg == "" || arg == "-" {
		return Target{}, false, nil
	}

	if strings.HasPrefix(arg, "ssh://") {
		return parseSSHURL(arg)
	}

	if isWindowsDrivePath(arg) {
		return Target{}, false, nil
	}

	// 로컬에 동일 이름의 파일/디렉터리가 존재하면 로컬 경로를 우선한다.
	if _, err := os.Stat(arg); err == nil {
		return Target{}, false, nil
	}

	return parseSCPTarget(arg)
}

func parseSSHURL(raw string) (Target, bool, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return Target{}, false, fmt.Errorf("유효하지 않은 SSH URL (%q): %w", raw, err)
	}

	host := u.Hostname()
	if host == "" {
		return Target{}, false, fmt.Errorf("SSH URL에 호스트가 비어 있습니다: %q", raw)
	}
	if err := validateSSHIdent("호스트", host); err != nil {
		return Target{}, false, err
	}

	var user string
	if u.User != nil {
		user = u.User.Username()
		if user != "" {
			if err := validateSSHIdent("사용자명", user); err != nil {
				return Target{}, false, err
			}
		}
	}

	port := u.Port()
	if port != "" {
		if err := validatePort(port); err != nil {
			return Target{}, false, err
		}
	}

	remotePath := u.Path
	if remotePath == "" || remotePath == "/" {
		return Target{}, false, fmt.Errorf("SSH URL에 원격 파일 경로가 비어 있습니다: %q", raw)
	}
	if remotePath == "/~" || strings.HasPrefix(remotePath, "/~/") {
		remotePath = remotePath[1:]
	}

	return Target{
		User: user,
		Host: host,
		Port: port,
		Path: remotePath,
	}, true, nil
}

func parseSCPTarget(arg string) (Target, bool, error) {
	colonIdx := strings.IndexByte(arg, ':')
	if colonIdx <= 0 || colonIdx == len(arg)-1 {
		return Target{}, false, nil
	}

	hostPart := arg[:colonIdx]
	remotePath := arg[colonIdx+1:]
	if strings.ContainsAny(hostPart, `/\`) {
		return Target{}, false, nil
	}

	var user, host string
	if atIdx := strings.LastIndexByte(hostPart, '@'); atIdx >= 0 {
		user = hostPart[:atIdx]
		host = hostPart[atIdx+1:]
		if host == "" {
			return Target{}, false, nil
		}
		if user == "" {
			return Target{}, false, fmt.Errorf("SSH 사용자명이 비어 있습니다: %q", arg)
		}
		if err := validateSSHIdent("사용자명", user); err != nil {
			return Target{}, false, err
		}
	} else {
		host = hostPart
	}

	if err := validateSSHIdent("호스트", host); err != nil {
		return Target{}, false, err
	}

	return Target{
		User: user,
		Host: host,
		Path: remotePath,
	}, true, nil
}

func isWindowsDrivePath(s string) bool {
	return len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func validateSSHIdent(field, value string) error {
	if value == "" {
		return fmt.Errorf("SSH %s가 비어 있습니다", field)
	}
	if strings.HasPrefix(value, "-") {
		return fmt.Errorf("유효하지 않은 SSH %s (%q): '-'로 시작할 수 없습니다", field, value)
	}
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("유효하지 않은 SSH %s (%q): 공백 또는 제어 문자를 포함할 수 없습니다", field, value)
		}
	}
	return nil
}

func validatePort(port string) error {
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("유효하지 않은 SSH 포트 (%q): 1~65535 범위여야 합니다", port)
	}
	return nil
}
