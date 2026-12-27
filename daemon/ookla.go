package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type ooklaServer struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Location string `json:"location"`
	Country  string `json:"country"`
}

type ooklaProgress struct {
	Phase      string   `json:"phase"`
	Progress   float64  `json:"progress"`
	Down       *float64 `json:"down"`
	Up         *float64 `json:"up"`
	Idle       *float64 `json:"idle"`
	DownLoaded *float64 `json:"downLoaded"`
	UpLoaded   *float64 `json:"upLoaded"`
}

type ooklaTransfer struct {
	Bandwidth *float64
	Bytes     int64
	Latency   struct{ IQM *float64 }
	Progress  float64
}

// Parse only public server metadata and measurements. The CLI also prints
// addresses, interface MACs and result URLs, which must stay out of state.
type ooklaEvent struct {
	Type      string
	Interface struct{ Name string }
	Server    ooklaServer
	Servers   []ooklaServer
	Ping      struct {
		Latency, Jitter *float64
		Progress        float64
	}
	Download, Upload ooklaTransfer
	PacketLoss       *float64
}

var (
	errOoklaOutput = errors.New("Ookla CLI 输出不完整或格式错误，请检查版本并更换节点重试")
	errOoklaDevice = errors.New("无法确认绑定到所选 WAN，请检查接口状态、地址与路由后重试")
	errOoklaServer = errors.New("Ookla 节点不可用，请刷新列表或更换节点")
)

func (s ooklaServer) valid() bool {
	if s.ID <= 0 || s.ID > 2147483647 || strings.TrimSpace(s.Name) == "" {
		return false
	}
	for _, field := range []string{s.Name, s.Location, s.Country} {
		if len(field) > 128 || strings.IndexFunc(field, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

func ooklaMbps(v *float64) *float64 {
	if v == nil {
		return nil
	}
	return qualityFloat(*v / 125000)
}

func (e ooklaEvent) check(device string, serverID int) error {
	if device != "" && (e.Type == "result" || e.Interface.Name != "") && e.Interface.Name != device {
		return errOoklaDevice
	}
	if serverID != 0 && (e.Type == "result" || e.Server.ID != 0) && e.Server.ID != serverID {
		return errOoklaServer
	}
	for _, v := range []*float64{e.Download.Bandwidth, e.Upload.Bandwidth, e.Download.Latency.IQM, e.Upload.Latency.IQM, e.Ping.Latency, e.Ping.Jitter, e.PacketLoss} {
		if v != nil && *v < 0 {
			return errOoklaOutput
		}
	}
	if e.PacketLoss != nil && *e.PacketLoss > 100 {
		return errOoklaOutput
	}
	return nil
}

func (e ooklaEvent) result() (qualitySpeed, error) {
	d, u := e.Download, e.Upload
	if !e.Server.valid() || e.Ping.Latency == nil || d.Bandwidth == nil || u.Bandwidth == nil || d.Bytes <= 0 || u.Bytes <= 0 {
		return qualitySpeed{}, errOoklaOutput
	}
	s := qualitySpeed{
		Server: e.Server.Name, ServerID: e.Server.ID,
		Down: ooklaMbps(d.Bandwidth), Up: ooklaMbps(u.Bandwidth),
		DownBytes: d.Bytes, UpBytes: u.Bytes, DownLoaded: d.Latency.IQM, UpLoaded: u.Latency.IQM,
		Idle: e.Ping.Latency, Jitter: e.Ping.Jitter, Loss: e.PacketLoss, OK: true,
	}
	for _, v := range []*float64{s.DownLoaded, s.UpLoaded} {
		if v != nil && (s.Loaded == nil || *v > *s.Loaded) {
			s.Loaded = v
		}
	}
	return s, nil
}

type ooklaStream struct {
	device   string
	serverID int
	current  ooklaProgress
	progress func(ooklaProgress)
	result   qualitySpeed
}

func (s *ooklaStream) consume(e ooklaEvent) error {
	if err := e.check(s.device, s.serverID); err != nil {
		return err
	}
	p := &s.current
	switch e.Type {
	case "ping":
		p.Idle, p.Progress = e.Ping.Latency, e.Ping.Progress
	case "download":
		p.Down, p.DownLoaded, p.Progress = ooklaMbps(e.Download.Bandwidth), e.Download.Latency.IQM, e.Download.Progress
	case "upload":
		p.Up, p.UpLoaded, p.Progress = ooklaMbps(e.Upload.Bandwidth), e.Upload.Latency.IQM, e.Upload.Progress
	case "result":
		if s.result.OK {
			return errOoklaOutput
		}
		result, err := e.result()
		s.result = result
		return err
	default:
		return nil
	}
	p.Phase = e.Type
	p.Progress = max(0, min(1, p.Progress))
	if s.progress != nil {
		s.progress(*p)
	}
	return nil
}

func ooklaRun(ctx context.Context, device string, serverID int, progress func(ooklaProgress)) (qualitySpeed, error) {
	stream := ooklaStream{device: device, serverID: serverID, progress: progress}
	if err := ooklaExecute(ctx, device, serverID, false, stream.consume); err != nil {
		return qualitySpeed{}, err
	}
	if !stream.result.OK {
		return qualitySpeed{}, errOoklaOutput
	}
	return stream.result, nil
}

func ooklaServers(ctx context.Context, device string) ([]ooklaServer, error) {
	var servers []ooklaServer
	err := ooklaExecute(ctx, device, 0, true, func(e ooklaEvent) error {
		if err := e.check(device, 0); err != nil {
			return err
		}
		for _, s := range e.Servers {
			if s.valid() && len(servers) < 32 {
				servers = append(servers, s)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(servers) == 0 {
		return nil, errOoklaServer
	}
	return servers, nil
}

func ooklaArgs(device string, serverID int, list bool) ([]string, error) {
	if serverID < 0 || serverID > 2147483647 || (list && serverID != 0) {
		return nil, errOoklaServer
	}
	args := []string{"--accept-license", "--accept-gdpr"}
	if list {
		args = append(args, "--servers", "--format=json")
	} else {
		args = append(args, "--format=jsonl", "--progress=yes", "--progress-update-interval=500")
		if serverID != 0 {
			args = append(args, "--server-id="+strconv.Itoa(serverID))
		}
	}
	if device != "" {
		if device == "lo" || !validInterface.MatchString(device) {
			return nil, errOoklaDevice
		}
		args = append(args, "--interface="+device)
	}
	return args, nil
}

func ooklaExecute(ctx context.Context, device string, serverID int, list bool, consume func(ooklaEvent) error) error {
	args, err := ooklaArgs(device, serverID, list)
	if err != nil {
		return err
	}
	if device != "" {
		iface, err := net.InterfaceByName(device)
		if err != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			return errOoklaDevice
		}
	}
	state, _, path := ooklaFind(true)
	switch state {
	case "unsupported":
		return errOoklaPlatform
	case "missing":
		return errors.New("缺少 Ookla CLI，请先安装")
	case "invalid":
		return errors.New("无法验证 Ookla CLI，请检查文件权限并安装官方版本")
	}
	// Isolate CLI settings and consent from the daemon's environment.
	home, err := os.MkdirTemp("/tmp", "wrtflow-ookla-*")
	if err != nil {
		return errors.New("无法创建临时目录，请检查 /tmp 空间及权限")
	}
	defer os.RemoveAll(home)
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "LANG=C"}
	return ooklaRead(ctx, cmd, consume)
}

type ooklaDiagnostic []byte

func (w *ooklaDiagnostic) Write(p []byte) (int, error) {
	*w = append(*w, p[:min(len(p), 4096-len(*w))]...)
	return len(p), nil
}

func ooklaRead(ctx context.Context, cmd *exec.Cmd, consume func(ooklaEvent) error) error {
	var diagnostic ooklaDiagnostic
	cmd.Stderr = &diagnostic
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return errors.New("无法读取 CLI 输出，请检查可用内存及文件句柄")
	}
	if err = cmd.Start(); err != nil {
		return errors.New("无法启动 Ookla CLI，请检查可执行权限、挂载选项和可用内存")
	}
	limited := &io.LimitedReader{R: stdout, N: 1 << 20}
	scanner := bufio.NewScanner(limited)
	var parseErr error
	for scanner.Scan() {
		if len(scanner.Bytes()) == 0 {
			continue
		}
		var e ooklaEvent
		if json.Unmarshal(scanner.Bytes(), &e) != nil {
			parseErr = errOoklaOutput
		} else if e.Type == "error" {
			parseErr = ooklaFailure(scanner.Text(), -1)
		} else {
			parseErr = consume(e)
		}
		if parseErr != nil {
			break
		}
	}
	if scanner.Err() != nil || limited.N == 0 {
		parseErr = errOoklaOutput
	}
	if parseErr != nil {
		_ = cmd.Process.Kill()
	}
	err = cmd.Wait()
	if ctx.Err() == context.DeadlineExceeded {
		return errors.New("Ookla CLI 超时，请检查网络或更换节点")
	}
	if ctx.Err() != nil {
		return errors.New("任务已取消，需要时请重新启动")
	}
	if parseErr != nil {
		return parseErr
	}
	if err != nil {
		return ooklaFailure(string(diagnostic), cmd.ProcessState.ExitCode())
	}
	return nil
}

// Never echo CLI diagnostics, which can include private network details.
func ooklaFailure(message string, code int) error {
	msg := strings.ToLower(message)
	switch {
	case strings.Contains(msg, "bind"), strings.Contains(msg, "interface"):
		return errOoklaDevice
	case strings.Contains(msg, "resolve"), strings.Contains(msg, "dns"):
		return errors.New("Ookla 域名解析失败，请检查 DNS 和 WAN 连接")
	case strings.Contains(msg, "certificate"), strings.Contains(msg, "ssl"), strings.Contains(msg, "tls"):
		return errors.New("Ookla TLS 验证失败，请检查系统时间与 CA 证书")
	case strings.Contains(msg, "license"), strings.Contains(msg, "gdpr"):
		return errors.New("Ookla 授权失败，请核对许可条款和 CLI 版本")
	case strings.Contains(msg, "config"):
		return errors.New("无法获取 Ookla 配置，请检查网络和防火墙设置")
	case strings.Contains(msg, "server"), strings.Contains(msg, "latency"):
		return errOoklaServer
	case strings.Contains(msg, "timeout"), strings.Contains(msg, "timed out"):
		return errors.New("连接 Ookla 超时，请检查网络并更换节点")
	}
	if code < 0 {
		return errors.New("Ookla CLI 执行中断，请检查网络和可用内存")
	}
	return fmt.Errorf("Ookla CLI 执行失败（退出码 %d），请检查网络和可用内存后重试", code)
}
