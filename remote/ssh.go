package remote

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultConnectTimeout은 SSH 연결 기본 제한 시간이다.
	DefaultConnectTimeout = 10 * time.Second
	// DefaultMaxBytes는 원격 파일 스트리밍의 기본 최대 허용 크기(100 MiB)이다.
	DefaultMaxBytes int64 = 100 << 20

	maxStderrBytes = 4096
)

// Fetcher는 원격 대상에서 파일 스트림을 여는 인터페이스다.
type Fetcher interface {
	Open(ctx context.Context, target Target) (io.ReadCloser, error)
}

// SSHOptions는 SSHFetcher의 동작 옵션을 정의한다.
type SSHOptions struct {
	Binary           string
	ConnectTimeout   time.Duration
	MaxBytes         int64
	DisableBatchMode bool
}

// SSHFetcher는 시스템 ssh CLI를 호출해 원격 파일을 안전하게 스트리밍한다.
type SSHFetcher struct {
	opts SSHOptions
}

// NewSSHFetcher는 기본값이 채워진 SSHFetcher를 생성한다.
func NewSSHFetcher(opts SSHOptions) *SSHFetcher {
	if opts.Binary == "" {
		opts.Binary = "ssh"
	}
	if opts.ConnectTimeout <= 0 {
		opts.ConnectTimeout = DefaultConnectTimeout
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultMaxBytes
	}
	return &SSHFetcher{opts: opts}
}

// QuotePOSIXPath는 원격 POSIX 셸에서 안전하게 사용할 수 있도록 경로를 이스케이프한다.
// 선두 "~" 또는 "~/"는 "$HOME" 확장만 허용하며 나머지 경로는 단일 인용부호로 감싼다.
func QuotePOSIXPath(remotePath string) (string, error) {
	if remotePath == "" {
		return "", fmt.Errorf("원격 파일 경로가 비어 있습니다")
	}
	if strings.IndexByte(remotePath, 0) >= 0 {
		return "", fmt.Errorf("원격 파일 경로에 NUL 문자를 포함할 수 없습니다")
	}
	if remotePath == "~" {
		return `"$HOME"`, nil
	}
	if strings.HasPrefix(remotePath, "~/") {
		return `"$HOME"/` + singleQuotePOSIX(remotePath[2:]), nil
	}
	return singleQuotePOSIX(remotePath), nil
}

func singleQuotePOSIX(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// BuildRemoteCatCommand는 원격 호스트에서 파일을 안전하게 출력하는 cat 명령 문자열을 생성한다.
func BuildRemoteCatCommand(remotePath string) (string, error) {
	quoted, err := QuotePOSIXPath(remotePath)
	if err != nil {
		return "", err
	}
	return "cat -- " + quoted, nil
}

// BuildArgs는 대상에 대한 ssh CLI 인자 목록을 검증하고 구성한다.
func (f *SSHFetcher) BuildArgs(target Target) ([]string, error) {
	if err := validateSSHIdent("호스트", target.Host); err != nil {
		return nil, err
	}
	if target.User != "" {
		if err := validateSSHIdent("사용자명", target.User); err != nil {
			return nil, err
		}
	}
	if target.Port != "" {
		if err := validatePort(target.Port); err != nil {
			return nil, err
		}
	}

	remoteCmd, err := BuildRemoteCatCommand(target.Path)
	if err != nil {
		return nil, err
	}

	timeout := f.opts.ConnectTimeout
	if timeout <= 0 {
		timeout = DefaultConnectTimeout
	}
	timeoutSecs := int(timeout / time.Second)
	if timeoutSecs < 1 {
		timeoutSecs = 1
	}

	args := make([]string, 0, 10)
	args = append(args, "-T", "-o", "ConnectTimeout="+strconv.Itoa(timeoutSecs))
	if !f.opts.DisableBatchMode {
		args = append(args, "-o", "BatchMode=yes")
	}
	if target.Port != "" {
		args = append(args, "-p", target.Port)
	}
	args = append(args, "--", target.Address(), remoteCmd)
	return args, nil
}

// Open은 원격 호스트의 파일을 ssh stdout 파이프로 열어 스트리밍 io.ReadCloser를 반환한다.
func (f *SSHFetcher) Open(ctx context.Context, target Target) (io.ReadCloser, error) {
	args, err := f.BuildArgs(target)
	if err != nil {
		return nil, err
	}

	binary := f.opts.Binary
	if binary == "" {
		binary = "ssh"
	}
	maxBytes := f.opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}

	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdin = bytes.NewReader(nil)
	stderrBuf := &limitedBuffer{limit: maxStderrBytes}
	cmd.Stderr = stderrBuf

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("SSH 출력 파이프 생성 실패 (%s): %w", target.Address(), err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("SSH 실행 실패 (%s): %w", target.Address(), err)
	}

	return &sshStreamReader{
		stdout:    stdout,
		cmd:       cmd,
		stderr:    stderrBuf,
		target:    target,
		ctx:       ctx,
		batchMode: !f.opts.DisableBatchMode,
		maxBytes:  maxBytes,
	}, nil
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			b.buf.Write(p[:remaining])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}

type sshStreamReader struct {
	stdout    io.ReadCloser
	cmd       *exec.Cmd
	stderr    *limitedBuffer
	target    Target
	ctx       context.Context
	batchMode bool
	maxBytes  int64
	readBytes int64
	exceeded  bool
	eof       atomic.Bool
	waitOnce  sync.Once
	waitErr   error
	closeOnce sync.Once
}

func (r *sshStreamReader) wait() error {
	r.waitOnce.Do(func() {
		r.waitErr = r.cmd.Wait()
	})
	return r.waitErr
}

func (r *sshStreamReader) limitErr() error {
	return fmt.Errorf("원격 파일 크기가 허용 한도(%d바이트)를 초과했습니다 (%s)", r.maxBytes, r.target.DisplayName())
}

func (r *sshStreamReader) Read(p []byte) (int, error) {
	if r.exceeded {
		return 0, r.limitErr()
	}

	allowed := r.maxBytes - r.readBytes + 1
	if int64(len(p)) > allowed {
		p = p[:allowed]
	}

	n, err := r.stdout.Read(p)
	r.readBytes += int64(n)
	if r.readBytes > r.maxBytes {
		r.exceeded = true
		return 0, r.limitErr()
	}

	if err == io.EOF {
		r.eof.Store(true)
		if waitErr := r.wait(); waitErr != nil {
			return n, r.formatWaitError(waitErr)
		}
		return n, io.EOF
	}
	if err != nil {
		if r.ctx.Err() != nil {
			return n, fmt.Errorf("SSH 전송이 취소되었습니다 (%s): %w", r.target.DisplayName(), r.ctx.Err())
		}
		return n, fmt.Errorf("원격 스트림 읽기 실패 (%s): %w", r.target.DisplayName(), err)
	}
	return n, nil
}

func (r *sshStreamReader) Close() error {
	r.closeOnce.Do(func() {
		_ = r.stdout.Close()
		if !r.eof.Load() && r.cmd.Process != nil {
			_ = r.cmd.Process.Kill()
		}
		_ = r.wait()
	})
	return nil
}

func (r *sshStreamReader) formatWaitError(waitErr error) error {
	if r.ctx.Err() != nil {
		return fmt.Errorf("SSH 전송이 취소되었습니다 (%s): %w", r.target.DisplayName(), r.ctx.Err())
	}

	stderrMsg := strings.TrimSpace(r.stderr.String())
	lower := strings.ToLower(stderrMsg)
	if r.batchMode && (strings.Contains(lower, "permission denied") ||
		strings.Contains(lower, "publickey") ||
		strings.Contains(lower, "authentication failed")) {
		return fmt.Errorf(
			"원격 SSH 인증 실패 (%s): %s (SSH 키 인증 또는 ssh-agent 설정을 확인하세요): %w",
			r.target.DisplayName(), stderrMsg, waitErr,
		)
	}
	if stderrMsg != "" {
		return fmt.Errorf("원격 파일 읽기 실패 (%s): %s: %w", r.target.DisplayName(), stderrMsg, waitErr)
	}
	return fmt.Errorf("원격 파일 읽기 실패 (%s): %w", r.target.DisplayName(), waitErr)
}
