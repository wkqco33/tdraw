package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wkqco33/LLM_client_go/ollama"
	"github.com/wkqco33/wcli"
	"github.com/wkqco33/wcli/logging"
	"github.com/wkqco33/wcli/rich"
	"golang.org/x/term"

	"github.com/wkqco33/tdraw/config"
	"github.com/wkqco33/tdraw/imgindex"
	"github.com/wkqco33/tdraw/imgutil"
	"github.com/wkqco33/tdraw/remote"
	"github.com/wkqco33/tdraw/render"
	"github.com/wkqco33/tdraw/vision"
)

// version은 빌드 시 ldflags로 주입된다: -X main.version=vX.Y.Z
var version = "dev"

const (
	heightScaleFactor = 4
	imageMetaRows     = 6
	imageMetaMinCols  = 40
	terminalMargin    = 2
)

// errFailed는 처리 실패를 알리는 센티넬 에러다. SilenceErrors로 자동 출력이
// 억제되므로 메시지는 호출부에서 직접 출력하고, main은 종료 코드 판정에만 사용한다.
var (
	errFailed      = errors.New("처리 실패")
	errUsage       = errors.New("사용법 오류")
	errInterrupted = errors.New("사용자 중단")
)

func main() {
	var (
		width      int
		colorMode  string
		noColor    bool
		quiet      bool
		noMeta     bool
		verbose    bool
		sshTimeout int
		askModel   string
		ollamaURL  string
		jsonOut    bool
		agentModel string
		agentURL   string
		agentJSON  bool
		ocrModel   string
		ocrURL     string
		ocrJSON    bool
		indexModel string
		indexURL   string
		indexOut   string
		findIndex  string
		findLimit  int
		findJSON   bool
	)

	cfg, err := config.Load()
	if err != nil {
		cfg = config.DefaultConfig()
	}

	defaultColor := cfg.Color
	if defaultColor == "" {
		defaultColor = "truecolor"
	}
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		defaultColor = "gray"
	}
	defaultSSHTimeout := cfg.SSH.Timeout
	if defaultSSHTimeout <= 0 {
		defaultSSHTimeout = 10
	}

	root := &wcli.Command{
		Use:     "tdraw [옵션] <이미지파일>...",
		Short:   "이미지를 터미널에 렌더링하는 CLI",
		Long:    "JPEG, PNG, GIF, WebP, BMP, PGM(PPM/PBM) 이미지를 터미널에 컬러로 출력한다.\nGIF는 애니메이션으로 무한 반복 재생하며 Ctrl+C로 종료한다.\n이미지 경로에 '-'를 지정하면 표준 입력(stdin)에서 이미지를 읽는다.\nSSH 원격 경로(host:/path 또는 ssh://[user@]host[:port]/path)를 지정하면 원격 이미지를 스트리밍으로 출력한다.",
		Version: "tdraw " + version,
		// 파일별 에러는 직접 출력하므로 wcli의 자동 에러 출력을 끈다.
		SilenceErrors: true,
		Run: func(ctx *wcli.Context) error {
			if noColor {
				colorMode = "gray"
			}
			if quiet {
				noMeta = true
			}
			setupLogger(verbose)
			return run(ctx, width, colorMode, noMeta, quiet, sshTimeout)
		},
	}

	root.Flags().IntVar(&width, "width", "w", cfg.Width, "출력 너비 (열 수, 0이면 터미널 너비와 높이에 맞춤)")
	root.Flags().StringVar(&colorMode, "color", "c", defaultColor, "컬러 모드: truecolor | 256 | gray")
	root.Flags().BoolVar(&noColor, "no-color", "", false, "컬러 출력 비활성화 (gray 모드 적용)")
	root.Flags().BoolVar(&quiet, "quiet", "q", cfg.Quiet, "진행률 및 보조 메시지 억제")
	root.Flags().BoolVar(&noMeta, "no-meta", "", cfg.NoMeta, "메타데이터 정보 박스 출력 생략")
	root.Flags().BoolVar(&verbose, "verbose", "V", false, "상세 진단 로그 출력 (stderr)")
	root.Flags().IntVar(&sshTimeout, "ssh-timeout", "", defaultSSHTimeout, "SSH 연결 제한 시간 (초)")
	root.Flags().SetValidation("color", validateColorMode)
	root.Flags().SetValidation("ssh-timeout", validateSSHTimeout)

	root.AddCommand(wcli.NewCompletionCommand(root))
	root.AddCommand(newConfigCommand())
	root.AddCommand(newAskCommand(&askModel, &ollamaURL, &jsonOut))
	root.AddCommand(newAgentCommand(&agentModel, &agentURL, &agentJSON))
	root.AddCommand(newOCRCommand(&ocrModel, &ocrURL, &ocrJSON))
	root.AddCommand(newIndexCommand(&indexModel, &indexURL, &indexOut))
	root.AddCommand(newFindCommand(&findIndex, &findLimit, &findJSON))

	if err := root.Execute(os.Args[1:]); err != nil {
		if errors.Is(err, errInterrupted) {
			os.Exit(130)
		}
		if errors.Is(err, errUsage) {
			os.Exit(2)
		}
		// 파일별 상세 에러는 run()에서 이미 출력했으므로(errFailed),
		// 그 외 프레임워크 레벨 에러(플래그 파싱/검증 등)만 여기서 출력한다.
		if !errors.Is(err, errFailed) {
			rich.Fprintln(os.Stderr, "[red][bold]오류:[/bold] %s[/red]", err.Error())
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func newAskCommand(model, ollamaURL *string, jsonOut *bool) *wcli.Command {
	ask := &wcli.Command{
		Use:   "ask <이미지파일> <질문>",
		Short: "Ollama Vision 모델로 이미지에 질문",
		Long:  "Ollama의 Vision 모델에 이미지를 전달하고 자연어 질문을 수행한다.",
		Run: func(ctx *wcli.Context) error {
			if len(ctx.Args) < 2 {
				return fmt.Errorf("%w: 이미지 파일과 질문을 지정하세요 (예: tdraw ask photo.jpg \"무엇이 보이나요?\")", errUsage)
			}

			configuredModel, configuredURL := resolveAIConfig(*model, *ollamaURL)

			reqCtx := ctx.Context
			if _, ok := reqCtx.Deadline(); !ok {
				var cancel context.CancelFunc
				reqCtx, cancel = context.WithTimeout(reqCtx, 60*time.Second)
				defer cancel()
			}

			client := ollama.New(ollama.Config{BaseURL: configuredURL})
			question := strings.Join(ctx.Args[1:], " ")
			answer, err := vision.AskFile(reqCtx, client, configuredModel, ctx.Args[0], question)
			if err != nil {
				return err
			}
			if *jsonOut {
				fmt.Printf("{\"image\":%q,\"model\":%q,\"answer\":%q}\n", ctx.Args[0], configuredModel, answer)
				return nil
			}
			fmt.Println(answer)
			return nil
		},
	}
	ask.Flags().StringVar(model, "model", "m", "", "Ollama Vision 모델 (기본값: TDRAW_LLM_MODEL 또는 설정값)")
	ask.Flags().StringVar(ollamaURL, "ollama-url", "", "", "Ollama OpenAI 호환 주소 (기본값: TDRAW_OLLAMA_URL 또는 설정값)")
	ask.Flags().BoolVar(jsonOut, "json", "j", false, "JSON 형식으로 출력")
	return ask
}

func newAgentCommand(model, ollamaURL *string, jsonOut *bool) *wcli.Command {
	agent := &wcli.Command{
		Use:   "agent <이미지파일> <요청>",
		Short: "Ollama Vision 에이전트로 이미지 작업 분석",
		Long:  "이미지를 분석하고 필요한 경우 읽기 전용 이미지 도구를 호출한다.",
		Run: func(ctx *wcli.Context) error {
			if len(ctx.Args) < 2 {
				return fmt.Errorf("%w: 이미지 파일과 요청을 지정하세요 (예: tdraw agent photo.jpg \"크기와 내용을 알려줘\")", errUsage)
			}
			configuredModel, configuredURL := resolveAIConfig(*model, *ollamaURL)

			reqCtx := ctx.Context
			if _, ok := reqCtx.Deadline(); !ok {
				var cancel context.CancelFunc
				reqCtx, cancel = context.WithTimeout(reqCtx, 60*time.Second)
				defer cancel()
			}

			client := ollama.New(ollama.Config{BaseURL: configuredURL})
			request := strings.Join(ctx.Args[1:], " ")
			answer, err := vision.RunAgentFile(reqCtx, client, configuredModel, ctx.Args[0], request)
			if err != nil {
				return err
			}
			if *jsonOut {
				fmt.Printf("{\"image\":%q,\"model\":%q,\"answer\":%q}\n", ctx.Args[0], configuredModel, answer)
				return nil
			}
			fmt.Println(answer)
			return nil
		},
	}
	agent.Flags().StringVar(model, "model", "m", "", "Ollama Vision 모델 (기본값: TDRAW_LLM_MODEL 또는 설정값)")
	agent.Flags().StringVar(ollamaURL, "ollama-url", "", "", "Ollama OpenAI 호환 주소 (기본값: TDRAW_OLLAMA_URL 또는 설정값)")
	agent.Flags().BoolVar(jsonOut, "json", "j", false, "JSON 형식으로 출력")
	return agent
}

func newOCRCommand(model, ollamaURL *string, jsonOut *bool) *wcli.Command {
	ocr := &wcli.Command{
		Use:   "ocr <이미지파일>",
		Short: "Ollama Vision 모델로 이미지의 텍스트 추출",
		Long:  "이미지의 텍스트를 줄바꿈과 읽기 순서를 유지해 추출한다.",
		Run: func(ctx *wcli.Context) error {
			if len(ctx.Args) != 1 {
				return fmt.Errorf("%w: 이미지 파일을 하나 지정하세요 (예: tdraw ocr screenshot.png)", errUsage)
			}
			configuredModel, configuredURL := resolveAIConfig(*model, *ollamaURL)

			reqCtx := ctx.Context
			if _, ok := reqCtx.Deadline(); !ok {
				var cancel context.CancelFunc
				reqCtx, cancel = context.WithTimeout(reqCtx, 60*time.Second)
				defer cancel()
			}

			client := ollama.New(ollama.Config{BaseURL: configuredURL})
			text, err := vision.OCRFile(reqCtx, client, configuredModel, ctx.Args[0])
			if err != nil {
				return err
			}
			if *jsonOut {
				fmt.Printf("{\"image\":%q,\"model\":%q,\"text\":%q}\n", ctx.Args[0], configuredModel, text)
				return nil
			}
			fmt.Println(text)
			return nil
		},
	}
	ocr.Flags().StringVar(model, "model", "m", "", "Ollama Vision 모델 (기본값: TDRAW_LLM_MODEL 또는 설정값)")
	ocr.Flags().StringVar(ollamaURL, "ollama-url", "", "", "Ollama OpenAI 호환 주소 (기본값: TDRAW_OLLAMA_URL 또는 설정값)")
	ocr.Flags().BoolVar(jsonOut, "json", "j", false, "JSON 형식으로 출력")
	return ocr
}

func newIndexCommand(model, ollamaURL, output *string) *wcli.Command {
	indexCmd := &wcli.Command{
		Use:   "index <디렉터리>",
		Short: "이미지 설명 인덱스 생성",
		Long:  "디렉터리의 이미지를 Ollama Vision으로 분석해 로컬 JSON 인덱스를 생성한다.",
		Run: func(ctx *wcli.Context) error {
			if len(ctx.Args) != 1 {
				return fmt.Errorf("%w: 인덱싱할 디렉터리를 하나 지정하세요", errUsage)
			}
			root := ctx.Args[0]
			indexPath := *output
			if indexPath == "" {
				indexPath = filepath.Join(root, ".tdraw", "index.json")
			}
			previous, err := imgindex.LoadIncremental(indexPath)
			switch {
			case errors.Is(err, imgindex.ErrInvalidIndex):
				fmt.Fprintln(os.Stderr, "기존 인덱스를 읽을 수 없어 다시 생성합니다.")
			case err != nil && !errors.Is(err, os.ErrNotExist):
				return fmt.Errorf("인덱스 로드 실패: %w", err)
			}
			configuredModel, configuredURL := resolveAIConfig(*model, *ollamaURL)
			client := ollama.New(ollama.Config{BaseURL: configuredURL})
			indexCtx, stop := signal.NotifyContext(ctx.Context, os.Interrupt)
			defer stop()
			idx, err := imgindex.BuildIncremental(indexCtx, root, client, imgindex.BuildOptions{
				Model:    configuredModel,
				Endpoint: configuredURL,
				Progress: func(path string) {
					fmt.Fprintf(os.Stderr, "분석 중: %s\n", path)
				},
			}, previous)
			if indexCtx.Err() != nil {
				return errInterrupted
			}
			if err != nil {
				return err
			}
			if err := idx.Save(indexPath); err != nil {
				return fmt.Errorf("인덱스 저장 실패: %w", err)
			}
			fmt.Fprintf(os.Stderr, "인덱스 생성 완료: %s (%d개)\n", indexPath, len(idx.Entries))
			return nil
		},
	}
	indexCmd.Flags().StringVar(model, "model", "m", "", "Ollama Vision 모델")
	indexCmd.Flags().StringVar(ollamaURL, "ollama-url", "", "", "Ollama OpenAI 호환 주소")
	indexCmd.Flags().StringVar(output, "output", "o", "", "인덱스 출력 경로 (기본값: <디렉터리>/.tdraw/index.json)")
	return indexCmd
}

func newFindCommand(indexPath *string, limit *int, jsonOut *bool) *wcli.Command {
	findCmd := &wcli.Command{
		Use:   "find <디렉터리> <검색어>",
		Short: "인덱스에서 이미지 검색",
		Long:  "로컬 이미지 인덱스의 경로와 Vision 설명을 대상으로 검색한다.",
		Run: func(ctx *wcli.Context) error {
			if len(ctx.Args) < 2 {
				return fmt.Errorf("%w: 검색할 디렉터리와 검색어를 지정하세요", errUsage)
			}
			path := *indexPath
			if path == "" {
				path = filepath.Join(ctx.Args[0], ".tdraw", "index.json")
			}
			idx, err := imgindex.Load(path)
			if err != nil {
				return fmt.Errorf("인덱스 로드 실패: %w (먼저 tdraw index를 실행하세요)", err)
			}
			cfg, _ := config.Load()
			searchLimit := *limit
			if searchLimit <= 0 {
				searchLimit = cfg.Find.Limit
				if searchLimit <= 0 {
					searchLimit = 20
				}
			}
			results := idx.Search(strings.Join(ctx.Args[1:], " "), searchLimit)
			if *jsonOut {
				data, err := json.Marshal(results)
				if err != nil {
					return err
				}
				fmt.Println(string(data))
				return nil
			}
			for _, entry := range results {
				fmt.Printf("%s\t%s\n", entry.Path, entry.Description)
			}
			return nil
		},
	}
	findCmd.Flags().StringVar(indexPath, "index", "i", "", "인덱스 파일 경로")
	findCmd.Flags().IntVar(limit, "limit", "n", 20, "최대 결과 수")
	findCmd.Flags().BoolVar(jsonOut, "json", "j", false, "JSON 형식으로 출력")
	return findCmd
}

func envOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func resolveAIConfig(modelFlag, urlFlag string) (string, string) {
	cfg, _ := config.Load()
	defaultModel := cfg.AI.Model
	if defaultModel == "" {
		defaultModel = "llava"
	}
	defaultURL := cfg.AI.OllamaURL
	if defaultURL == "" {
		defaultURL = "http://localhost:11434/v1"
	}

	model := modelFlag
	if model == "" {
		model = envOrDefault("TDRAW_LLM_MODEL", defaultModel)
	}
	url := urlFlag
	if url == "" {
		url = envOrDefault("TDRAW_OLLAMA_URL", defaultURL)
	}
	return model, url
}

func newConfigCommand() *wcli.Command {
	cfgCmd := &wcli.Command{
		Use:   "config <서브커맨드>",
		Short: "tdraw 설정 관리 (init, path, show, set, get)",
		Long:  "tdraw의 환경 설정을 관리한다.\n서브커맨드: init, path, show, set, get",
		Run: func(ctx *wcli.Context) error {
			rich.Fprintln(os.Stderr, "[red]서브커맨드를 지정하세요: init | path | show | set | get (도움말: tdraw config -h)[/red]")
			return errUsage
		},
	}
	cfgCmd.AddCommand(newConfigInitCommand())
	cfgCmd.AddCommand(newConfigPathCommand())
	cfgCmd.AddCommand(newConfigShowCommand())
	cfgCmd.AddCommand(newConfigGetCommand())
	cfgCmd.AddCommand(newConfigSetCommand())
	return cfgCmd
}

func newConfigInitCommand() *wcli.Command {
	var force bool
	initCmd := &wcli.Command{
		Use:   "init",
		Short: "기본 설정 파일 생성",
		Long:  "기본값으로 tdraw 설정 파일을 생성한다. 이미 파일이 존재하면 --force 없이는 덮어쓰지 않는다.",
		Run: func(ctx *wcli.Context) error {
			path, err := config.DefaultPath()
			if err != nil {
				rich.Fprintln(os.Stderr, "[red]오류:[/red] %s", err.Error())
				return errFailed
			}
			if _, err := os.Stat(path); err == nil && !force {
				rich.Fprintln(os.Stderr, "[red]오류:[/red] 설정 파일이 이미 존재합니다: %s (덮어쓰려면 --force를 사용하세요)", path)
				return errFailed
			}
			cfg := config.DefaultConfig()
			if err := cfg.SaveTo(path); err != nil {
				rich.Fprintln(os.Stderr, "[red]설정 파일 생성 실패:[/red] %s", err.Error())
				return errFailed
			}
			rich.Fprintln(os.Stderr, "[green]설정 파일이 생성되었습니다:[/green] %s", path)
			return nil
		},
	}
	initCmd.Flags().BoolVar(&force, "force", "f", false, "기존 설정 파일이 있어도 덮어쓰기")
	return initCmd
}

func newConfigPathCommand() *wcli.Command {
	return &wcli.Command{
		Use:   "path",
		Short: "설정 파일 경로 출력",
		Long:  "현재 tdraw가 사용하는 설정 파일의 전체 경로를 출력한다.",
		Run: func(ctx *wcli.Context) error {
			path, err := config.DefaultPath()
			if err != nil {
				rich.Fprintln(os.Stderr, "[red]오류:[/red] %s", err.Error())
				return errFailed
			}
			fmt.Println(path)
			return nil
		},
	}
}

func newConfigShowCommand() *wcli.Command {
	return &wcli.Command{
		Use:   "show",
		Short: "현재 설정 출력",
		Long:  "현재 tdraw 설정을 JSON 형식으로 출력한다.",
		Run: func(ctx *wcli.Context) error {
			cfg, err := config.Load()
			if err != nil {
				rich.Fprintln(os.Stderr, "[red]설정 로드 실패:[/red] %s", err.Error())
				return errFailed
			}
			data, err := json.MarshalIndent(cfg, "", "  ")
			if err != nil {
				rich.Fprintln(os.Stderr, "[red]오류:[/red] %s", err.Error())
				return errFailed
			}
			fmt.Println(string(data))
			return nil
		},
	}
}

func newConfigGetCommand() *wcli.Command {
	return &wcli.Command{
		Use:   "get <키>",
		Short: "설정 값 조회",
		Long:  "지정된 키의 현재 설정값을 출력한다 (예: tdraw config get ai.model).",
		Run: func(ctx *wcli.Context) error {
			if len(ctx.Args) != 1 {
				return fmt.Errorf("%w: 조회할 키를 하나 지정하세요 (예: tdraw config get ai.model)", errUsage)
			}
			cfg, err := config.Load()
			if err != nil {
				rich.Fprintln(os.Stderr, "[red]설정 로드 실패:[/red] %s", err.Error())
				return errFailed
			}
			val, err := cfg.Get(ctx.Args[0])
			if err != nil {
				rich.Fprintln(os.Stderr, "[red]오류:[/red] %s", err.Error())
				return errFailed
			}
			fmt.Println(val)
			return nil
		},
	}
}

func newConfigSetCommand() *wcli.Command {
	return &wcli.Command{
		Use:   "set <키> <값>",
		Short: "설정 값 변경 및 저장",
		Long:  "지정된 키의 값을 수정하고 설정 파일에 저장한다 (예: tdraw config set ai.model llama3.2-vision).",
		Run: func(ctx *wcli.Context) error {
			if len(ctx.Args) != 2 {
				return fmt.Errorf("%w: 설정할 키와 값을 지정하세요 (예: tdraw config set ai.model llama3.2-vision)", errUsage)
			}
			cfg, err := config.Load()
			if err != nil {
				rich.Fprintln(os.Stderr, "[red]설정 로드 실패:[/red] %s", err.Error())
				return errFailed
			}
			key, val := ctx.Args[0], ctx.Args[1]
			if err := cfg.Set(key, val); err != nil {
				rich.Fprintln(os.Stderr, "[red]오류:[/red] %s", err.Error())
				return errFailed
			}
			if err := cfg.Save(); err != nil {
				rich.Fprintln(os.Stderr, "[red]설정 저장 실패:[/red] %s", err.Error())
				return errFailed
			}
			rich.Fprintln(os.Stderr, "[green]설정이 저장되었습니다:[/green] %s = %s", key, val)
			return nil
		},
	}
}

type imageSource struct {
	raw      string
	isRemote bool
	target   remote.Target
}

func parseImageSource(arg string) (imageSource, error) {
	target, isRemote, err := remote.ParseTarget(arg)
	if err != nil {
		return imageSource{}, err
	}
	return imageSource{
		raw:      arg,
		isRemote: isRemote,
		target:   target,
	}, nil
}

func (s imageSource) displayName() string {
	if s.raw == "-" {
		return "stdin"
	}
	if s.isRemote {
		return s.target.DisplayName()
	}
	return filepath.Base(s.raw)
}

func (s imageSource) ext() string {
	if s.isRemote {
		return s.target.Ext()
	}
	return filepath.Ext(s.raw)
}

func (s imageSource) isGIF() bool {
	return strings.ToLower(s.ext()) == ".gif"
}

func run(ctx *wcli.Context, width int, colorMode string, noMeta, quiet bool, sshTimeout int) error {
	args := ctx.Args
	if len(args) == 0 {
		rich.Fprintln(os.Stderr, "[red]이미지 파일을 지정하세요 (도움말: tdraw -h)[/red]")
		return errUsage
	}
	if err := validateImageInputs(args, isTTY(os.Stdin)); err != nil {
		rich.Fprintln(os.Stderr, "[red]오류:[/red] %s", err.Error())
		return err
	}

	mode := parseColorMode(colorMode)
	fetcher := remote.NewSSHFetcher(remote.SSHOptions{
		ConnectTimeout: time.Duration(sshTimeout) * time.Second,
	})

	logging.Debug("렌더링 시작: 파일 %d개, 컬러=%s", len(args), colorMode)

	// Ctrl+C로 GIF 애니메이션 재생이나 원격 SSH 전송을 중단할 수 있도록 시그널 컨텍스트 사용
	sigCtx, stop := signal.NotifyContext(ctx.Context, os.Interrupt)
	defer stop()

	failed := false
	for i, path := range args {
		if i > 0 {
			fmt.Println()
		}
		src, err := parseImageSource(path)
		if err != nil {
			rich.Fprintln(os.Stderr, "[red]오류 (%s): %s[/red]", path, err.Error())
			failed = true
			continue
		}
		cols, rows := render.TermSize()
		tty := isTTY(os.Stdout)
		showMeta := !noMeta && tty
		if width <= 0 && showMeta {
			showMeta = imageMetadataFits(src.displayName(), cols, rows)
		}
		targetW, targetH := imageTargetSize(width, cols, rows, tty, showMeta)
		if err := showImage(sigCtx, src, fetcher, targetW, targetH, mode, !showMeta, quiet); err != nil {
			if sigCtx.Err() != nil {
				return errInterrupted
			}
			rich.Fprintln(os.Stderr, "[red]오류 (%s): %s[/red]", src.displayName(), err.Error())
			failed = true
		}
		if sigCtx.Err() != nil {
			return errInterrupted
		}
	}

	if failed {
		return errFailed
	}
	return nil
}

func imageTargetSize(width, cols, rows int, tty, showMeta bool) (int, int) {
	if width > 0 {
		return width, width * heightScaleFactor
	}
	if !tty {
		return cols, cols * heightScaleFactor
	}
	// Leave room for the final newline, the shell prompt, and any metadata.
	rows -= terminalMargin
	if showMeta {
		rows -= imageMetaRows
	}
	return max(1, cols-1), 2 * max(1, rows)
}

func imageMetadataFits(path string, cols, rows int) bool {
	if cols < imageMetaMinCols || rows <= imageMetaRows+terminalMargin {
		return false
	}
	name := filepath.Base(path)
	if path == "-" {
		name = "stdin"
	}
	// The title has an icon and a space, two padding cells, and two borders.
	return !strings.ContainsAny(name, "\r\n\t") && rich.DisplayWidth("🎬 "+name)+4 < cols
}

func validateImageInputs(args []string, stdinIsTTY bool) error {
	if stdinIsTTY {
		for _, path := range args {
			if path == "-" {
				return fmt.Errorf("%w: stdin이 터미널입니다. 파이프 또는 리다이렉션으로 이미지 데이터를 전달하세요", errUsage)
			}
		}
	}
	return nil
}

func showImage(ctx context.Context, src imageSource, fetcher remote.Fetcher, targetW, targetH int, mode render.ColorMode, noMeta, quiet bool) error {
	// GIF는 애니메이션으로 재생 (파일 확장자가 .gif인 경우)
	if src.isGIF() {
		return showGIF(ctx, src, fetcher, targetW, targetH, mode, noMeta, quiet)
	}

	name := src.displayName()

	// 진행 표시는 stderr로 출력해 stdout(이미지) 파이프를 오염시키지 않는다.
	useSpinner := !quiet && isTTY(os.Stderr) && os.Getenv("TERM") != "dumb" && os.Getenv("NO_COLOR") == ""
	var sp *rich.Spinner
	if useSpinner {
		sp = rich.NewSpinner(os.Stderr)
		if src.isRemote {
			sp.Start(fmt.Sprintf("원격 이미지 가져오는 중 (%s)", src.target.Host))
		} else {
			sp.Start("이미지 로딩 중")
		}
	}
	t0 := time.Now()
	var (
		info *imgutil.ImageInfo
		err  error
	)
	if src.isRemote {
		stream, openErr := fetcher.Open(ctx, src.target)
		if openErr != nil {
			if sp != nil {
				sp.Stop("")
			}
			return openErr
		}
		defer stream.Close()
		info, err = imgutil.LoadReaderContext(ctx, stream, name)
	} else {
		info, err = imgutil.LoadContext(ctx, src.raw)
	}
	if err != nil {
		if sp != nil {
			sp.Stop("")
		}
		return err
	}
	logging.Debug("%s 디코드: %s %dx%d (%v)", name, info.Format, info.Width, info.Height, time.Since(t0))

	if sp != nil {
		sp.UpdateText("리사이즈 중")
	}
	t1 := time.Now()
	resized := imgutil.Resize(info.Image, targetW, targetH)
	if sp != nil {
		sp.Stop("")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	rb := resized.Bounds()
	logging.Debug("%s 리사이즈: %dx%d (%v)", name, rb.Dx(), rb.Dy(), time.Since(t1))

	// 메타 박스는 stdout이 TTY이고 no-meta가 아닐 때만 출력
	if !noMeta && isTTY(os.Stdout) {
		icon := "📄 "
		if src.isRemote {
			icon = "🌐 "
		}
		printMetaBox(icon+name, "cyan",
			info.Format, info.Width, info.Height, rb.Dx(), rb.Dy()/2, -1)
	}

	render.Render(os.Stdout, resized, mode)
	return nil
}

func showGIF(ctx context.Context, src imageSource, fetcher remote.Fetcher, targetW, targetH int, mode render.ColorMode, noMeta, quiet bool) error {
	useSpinner := !quiet && isTTY(os.Stderr) && os.Getenv("TERM") != "dumb" && os.Getenv("NO_COLOR") == ""
	var sp *rich.Spinner
	if useSpinner {
		sp = rich.NewSpinner(os.Stderr)
		if src.isRemote {
			sp.Start(fmt.Sprintf("원격 GIF 가져오는 중 (%s)", src.target.Host))
		} else {
			sp.Start("GIF 준비 중")
		}
	}
	start := time.Now()
	var (
		anim *imgutil.GIFAnim
		err  error
	)
	if src.isRemote {
		stream, openErr := fetcher.Open(ctx, src.target)
		if openErr != nil {
			if sp != nil {
				sp.Stop("")
			}
			return openErr
		}
		defer stream.Close()
		anim, err = imgutil.LoadResizedGIFReader(ctx, stream, targetW, targetH)
	} else {
		anim, err = imgutil.LoadResizedGIF(ctx, src.raw, targetW, targetH)
	}
	if sp != nil {
		sp.Stop("")
	}
	if err != nil {
		return err
	}

	rb := anim.Frames[0].Bounds()
	name := src.displayName()
	logging.Debug("%s GIF 준비: 원본=%dx%d 출력=%dx%d 프레임=%d (%v)",
		name, anim.Width, anim.Height, rb.Dx(), rb.Dy(), len(anim.Frames), time.Since(start))

	if !noMeta && isTTY(os.Stdout) {
		printMetaBox("🎬 "+name, "magenta",
			"GIF", anim.Width, anim.Height, rb.Dx(), rb.Dy()/2, len(anim.Frames))
	}

	render.PlayGIF(ctx, os.Stdout, anim.Frames, anim.Delays, mode)
	return nil
}

// printMetaBox는 이미지 메타정보를 rich.Box로 stdout에 출력한다.
// 라벨 세로 정렬은 rich.DisplayWidth(전각=2 반영)로 계산하고, 테두리 정렬은
// rich.Box가 처리한다. accent는 제목 색상, frames > 0이면 GIF로 간주한다.
func printMetaBox(title, accent, format string, origW, origH, outW, outH, frames int) {
	rows := []metaKV{
		{"포맷", strings.ToUpper(format)},
		{"원본", fmt.Sprintf("%d x %d", origW, origH)},
		{"출력", fmt.Sprintf("%d x %d", outW, outH)},
	}
	if frames > 0 {
		rows = append(rows, metaKV{"프레임", fmt.Sprintf("%d  (Ctrl+C로 종료)", frames)})
	}
	printMetaRows(title, accent, rows)
}

// metaKV는 메타 박스의 한 행(라벨, 값)이다.
type metaKV struct{ k, v string }

// printMetaRows는 key-value 행들로 rich.Box 메타 박스를 stdout에 출력한다.
func printMetaRows(title, accent string, rows []metaKV) {
	// 가장 넓은 라벨 기준으로 값을 세로 정렬한다.
	labelW := 0
	for _, r := range rows {
		if w := rich.DisplayWidth(r.k); w > labelW {
			labelW = w
		}
	}

	var b strings.Builder
	for i, r := range rows {
		if i > 0 {
			b.WriteByte('\n')
		}
		gap := strings.Repeat(" ", labelW-rich.DisplayWidth(r.k)+2)
		fmt.Fprintf(&b, "[dim]%s[/dim]%s%s", r.k, gap, r.v)
	}

	rich.NewBox(b.String()).
		WithTitle(fmt.Sprintf("[%s]%s[/%s]", accent, title, accent)).
		Render(os.Stdout)
}

// setupLogger는 진단 로거를 stderr에 설정한다.
// verbose면 Debug, 아니면 Warn 이상만 출력해 평상시 조용하게 유지한다.
func setupLogger(verbose bool) {
	level := logging.LevelWarn
	if verbose {
		level = logging.LevelDebug
	}
	logging.SetLogger(logging.NewDefaultLogger(os.Stderr, level, true))
}

// isTTY는 f가 터미널에 연결되어 있는지 반환한다.
func isTTY(f *os.File) bool {
	return term.IsTerminal(int(f.Fd()))
}

func parseColorMode(s string) render.ColorMode {
	switch strings.ToLower(s) {
	case "256":
		return render.Color256
	case "gray", "grey":
		return render.ColorGray
	default:
		return render.ColorTruecolor
	}
}

func validateColorMode(val string) error {
	switch strings.ToLower(val) {
	case "truecolor", "256", "gray", "grey":
		return nil
	default:
		return fmt.Errorf("컬러 모드는 truecolor | 256 | gray 중 하나여야 합니다 (입력값: %q)", val)
	}
}

func validateSSHTimeout(val string) error {
	n, err := strconv.Atoi(val)
	if err != nil || n <= 0 {
		return fmt.Errorf("ssh-timeout은 1 이상의 정수(초)여야 합니다 (입력값: %q)", val)
	}
	return nil
}
