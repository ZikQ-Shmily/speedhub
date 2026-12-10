package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"openwrt-speedhub/internal/protocol"
)

// ProgressCallback emits throttled live speedtest progress updates.
type ProgressCallback func(protocol.SpeedtestProgress)

// RunSpeedtest executes a validated speedtest command on OpenWrt.
func RunSpeedtest(
	parentCtx context.Context,
	taskID string,
	cmd protocol.SpeedtestCommand,
	httpBase string,
	nodeID string,
	nodeSecret string,
	onProgress ProgressCallback,
) protocol.SpeedtestResult {
	started := time.Now()
	if err := cmd.Validate(); err != nil {
		return failedResult(taskID, cmd, started, "指令参数校验失败: "+err.Error())
	}

	ctx, cancel := context.WithTimeout(parentCtx, time.Duration(cmd.TimeoutSec)*time.Second)
	defer cancel()

	getPeakCPU := StartPeakCPUMonitor(ctx)

	var res protocol.SpeedtestResult
	switch cmd.Engine {
	case protocol.EngineOokla:
		res = runOokla(ctx, taskID, cmd, onProgress)
	case protocol.EngineHTTPDirect:
		res = runHTTPDirect(ctx, taskID, cmd, httpBase, nodeID, nodeSecret, onProgress)
	default:
		res = failedResult(taskID, cmd, started, "不支持的测速引擎: "+cmd.Engine)
	}

	res.CPUPeakPct = getPeakCPU()
	res.DurationMs = time.Since(started).Milliseconds()
	if res.TestedAt == "" {
		res.TestedAt = time.Now().UTC().Format(time.RFC3339)
	}
	return res
}

func failedResult(taskID string, cmd protocol.SpeedtestCommand, started time.Time, msg string) protocol.SpeedtestResult {
	return protocol.SpeedtestResult{
		TaskID:     taskID,
		Status:     protocol.TaskFailed,
		Engine:     cmd.Engine,
		Interface:  cmd.Interface,
		DurationMs: time.Since(started).Milliseconds(),
		ErrorMsg:   msg,
		TestedAt:   time.Now().UTC().Format(time.RFC3339),
	}
}

// --- Ookla Speedtest CLI JSONL Runner ---

type ooklaLine struct {
	Type       string  `json:"type"`
	Level      string  `json:"level"`
	Message    string  `json:"message"`
	Error      string  `json:"error"`
	ISP        string  `json:"isp"`
	PacketLoss float64 `json:"packetLoss"`
	Ping       *struct {
		Jitter   float64 `json:"jitter"`
		Latency  float64 `json:"latency"`
		Progress float64 `json:"progress"`
	} `json:"ping"`
	Download *struct {
		Bandwidth int64   `json:"bandwidth"`
		Bytes     int64   `json:"bytes"`
		Elapsed   int64   `json:"elapsed"`
		Progress  float64 `json:"progress"`
	} `json:"download"`
	Upload *struct {
		Bandwidth int64   `json:"bandwidth"`
		Bytes     int64   `json:"bytes"`
		Elapsed   int64   `json:"elapsed"`
		Progress  float64 `json:"progress"`
	} `json:"upload"`
	Interface *struct {
		Name       string `json:"name"`
		ExternalIP string `json:"externalIp"`
	} `json:"interface"`
	Server *struct {
		ID       int    `json:"id"`
		Name     string `json:"name"`
		Location string `json:"location"`
		Country  string `json:"country"`
	} `json:"server"`
	Result *struct {
		ID  string `json:"id"`
		URL string `json:"url"`
	} `json:"result"`
}

func runOokla(ctx context.Context, taskID string, cmd protocol.SpeedtestCommand, onProgress ProgressCallback) protocol.SpeedtestResult {
	started := time.Now()
	bin, ok := DetectOokla()
	if !ok {
		return failedResult(taskID, cmd, started, "未检测到官方 Ookla Speedtest CLI (/usr/bin/speedtest)，请重新运行安装脚本启用 --with-ookla 或切换为 VPS 直连测速")
	}

	args := []string{
		"--accept-license",
		"--accept-gdpr",
		"--format=jsonl",
		"--progress=yes",
	}
	if cmd.Interface != "" {
		args = append(args, "-I", cmd.Interface)
	}
	if cmd.ServerID != "" {
		args = append(args, "-s", cmd.ServerID)
	}

	if onProgress != nil {
		onProgress(protocol.SpeedtestProgress{
			Phase:       "init",
			ProgressPct: 5,
			Message:     "正在连接 Ookla 测速节点...",
		})
	}

	proc := exec.CommandContext(ctx, bin, args...)
	stdout, err := proc.StdoutPipe()
	if err != nil {
		return failedResult(taskID, cmd, started, "创建输出管道失败: "+err.Error())
	}
	var stderrBuf bytes.Buffer
	proc.Stderr = &stderrBuf

	if err := proc.Start(); err != nil {
		return failedResult(taskID, cmd, started, "启动 speedtest 失败: "+err.Error())
	}

	var (
		finalRaw   string
		finalEvent *ooklaLine
		lastError  string
		lastEmit   time.Time
		serverName string
	)

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev ooklaLine
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}

		if ev.Error != "" {
			lastError = ev.Error
		}
		switch ev.Type {
		case "log":
			if strings.EqualFold(ev.Level, "error") && ev.Message != "" {
				lastError = ev.Message
			}
		case "testStart":
			if ev.Server != nil {
				serverName = ev.Server.Name
				if ev.Server.Location != "" {
					serverName += " (" + ev.Server.Location + ")"
				}
			}
			if onProgress != nil {
				onProgress(protocol.SpeedtestProgress{
					Phase:       "ping",
					ProgressPct: 10,
					Message:     "测速点：" + serverName,
				})
				lastEmit = time.Now()
			}
		case "ping":
			if ev.Ping != nil && onProgress != nil && time.Since(lastEmit) >= 350*time.Millisecond {
				pct := 10.0 + ev.Ping.Progress*15.0
				onProgress(protocol.SpeedtestProgress{
					Phase:       "ping",
					ProgressPct: round1(pct),
					PingMs:      round2(ev.Ping.Latency),
					Message:     fmt.Sprintf("延迟探测 %.1f ms", ev.Ping.Latency),
				})
				lastEmit = time.Now()
			}
		case "download":
			if ev.Download != nil && onProgress != nil && time.Since(lastEmit) >= 350*time.Millisecond {
				mbps := float64(ev.Download.Bandwidth) * 8.0 / 1_000_000.0
				pct := 25.0 + ev.Download.Progress*37.0
				onProgress(protocol.SpeedtestProgress{
					Phase:       "download",
					ProgressPct: round1(pct),
					CurrentMbps: round2(mbps),
					Message:     fmt.Sprintf("下行测速 %.1f Mbps", mbps),
				})
				lastEmit = time.Now()
			}
		case "upload":
			if ev.Upload != nil && onProgress != nil && time.Since(lastEmit) >= 350*time.Millisecond {
				mbps := float64(ev.Upload.Bandwidth) * 8.0 / 1_000_000.0
				pct := 62.0 + ev.Upload.Progress*36.0
				onProgress(protocol.SpeedtestProgress{
					Phase:       "upload",
					ProgressPct: round1(pct),
					CurrentMbps: round2(mbps),
					Message:     fmt.Sprintf("上行测速 %.1f Mbps", mbps),
				})
				lastEmit = time.Now()
			}
		case "result":
			cp := ev
			finalEvent = &cp
			finalRaw = line
		}
	}

	waitErr := proc.Wait()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		r := failedResult(taskID, cmd, started, "Ookla 测速超时")
		r.Status = protocol.TaskTimeout
		return r
	}
	if finalEvent == nil {
		msg := lastError
		if msg == "" {
			msg = extractOoklaStderrError(stderrBuf.String())
		}
		if msg == "" && waitErr != nil {
			msg = waitErr.Error()
		}
		if msg == "" {
			msg = "Ookla 未返回有效测速结果"
		}
		return failedResult(taskID, cmd, started, msg)
	}

	res := protocol.SpeedtestResult{
		TaskID:     taskID,
		Status:     protocol.TaskSuccess,
		Engine:     protocol.EngineOokla,
		Interface:  cmd.Interface,
		PacketLoss: round2(finalEvent.PacketLoss),
		ISP:        finalEvent.ISP,
		RawJSON:    finalRaw,
		TestedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	if finalEvent.Ping != nil {
		res.PingMs = round2(finalEvent.Ping.Latency)
		res.JitterMs = round2(finalEvent.Ping.Jitter)
	}
	if finalEvent.Download != nil {
		res.DownloadMbps = round2(float64(finalEvent.Download.Bandwidth) * 8.0 / 1_000_000.0)
		res.BytesRx = finalEvent.Download.Bytes
	}
	if finalEvent.Upload != nil {
		res.UploadMbps = round2(float64(finalEvent.Upload.Bandwidth) * 8.0 / 1_000_000.0)
		res.BytesTx = finalEvent.Upload.Bytes
	}
	if finalEvent.Interface != nil {
		res.ExternalIP = finalEvent.Interface.ExternalIP
		if res.Interface == "" {
			res.Interface = finalEvent.Interface.Name
		}
	}
	if finalEvent.Server != nil {
		res.ServerID = strconv.Itoa(finalEvent.Server.ID)
		res.ServerName = finalEvent.Server.Name
		res.ServerLocation = strings.Trim(strings.Join([]string{finalEvent.Server.Location, finalEvent.Server.Country}, ", "), ", ")
	}
	if finalEvent.Result != nil {
		res.ResultURL = finalEvent.Result.URL
	}
	return res
}

// --- Built-in VPS HTTP Direct Speedtest Runner ---

func newBoundHTTPClient(ifaceName string, timeout time.Duration) *http.Client {
	dialer := &net.Dialer{
		Timeout:   10 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	if ipStr := FindInterfaceIP(ifaceName); ipStr != "" {
		if ip := net.ParseIP(ipStr); ip != nil {
			dialer.LocalAddr = &net.TCPAddr{IP: ip}
		}
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:         dialer.DialContext,
			MaxIdleConnsPerHost: 8,
			DisableCompression:  true,
		},
	}
}

func runHTTPDirect(
	ctx context.Context,
	taskID string,
	cmd protocol.SpeedtestCommand,
	httpBase string,
	nodeID string,
	nodeSecret string,
	onProgress ProgressCallback,
) protocol.SpeedtestResult {
	started := time.Now()
	base := strings.TrimRight(httpBase, "/")
	client := newBoundHTTPClient(cmd.Interface, time.Duration(cmd.TimeoutSec)*time.Second)

	// 1. Ping probes (5x)
	if onProgress != nil {
		onProgress(protocol.SpeedtestProgress{Phase: "ping", ProgressPct: 10, Message: "正在探测至 VPS 管理端延迟..."})
	}
	rtts := make([]float64, 0, 5)
	for i := 0; i < 5; i++ {
		t0 := time.Now()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/speedtest/ping", nil)
		req.Header.Set("X-Node-ID", nodeID)
		req.Header.Set("X-Node-Secret", nodeSecret)
		resp, err := client.Do(req)
		if err != nil {
			return failedResult(taskID, cmd, started, "直连 VPS 延迟探测失败: "+err.Error())
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return failedResult(taskID, cmd, started, fmt.Sprintf("VPS 测速接口返回异常状态码: %d", resp.StatusCode))
		}
		rtts = append(rtts, float64(time.Since(t0).Microseconds())/1000.0)
	}
	pingMs, jitterMs := calcPingAndJitter(rtts)

	// 2. Parallel Download (4 streams, 6s window)
	dlCtx, dlCancel := context.WithTimeout(ctx, 6*time.Second)
	var dlBytes int64
	dlStart := time.Now()
	var dlWG sync.WaitGroup
	doneDL := make(chan struct{})
	go func() {
		ticker := time.NewTicker(400 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-doneDL:
				return
			case <-ticker.C:
				el := time.Since(dlStart).Seconds()
				if el > 0.2 && onProgress != nil {
					mbps := float64(atomic.LoadInt64(&dlBytes)) * 8.0 / (el * 1_000_000.0)
					pct := 20.0 + math.Min(1.0, el/6.0)*38.0
					onProgress(protocol.SpeedtestProgress{
						Phase:       "download",
						ProgressPct: round1(pct),
						CurrentMbps: round2(mbps),
						PingMs:      pingMs,
						Message:     fmt.Sprintf("VPS 直连下行 %.1f Mbps", mbps),
					})
				}
			}
		}
	}()

	for i := 0; i < 4; i++ {
		dlWG.Add(1)
		go func() {
			defer dlWG.Done()
			buf := make([]byte, 64*1024)
			for dlCtx.Err() == nil {
				req, _ := http.NewRequestWithContext(dlCtx, http.MethodGet, base+"/speedtest/download?bytes=16777216", nil)
				req.Header.Set("X-Node-ID", nodeID)
				req.Header.Set("X-Node-Secret", nodeSecret)
				resp, err := client.Do(req)
				if err != nil {
					return
				}
				for {
					n, rerr := resp.Body.Read(buf)
					if n > 0 {
						atomic.AddInt64(&dlBytes, int64(n))
					}
					if rerr != nil {
						break
					}
				}
				_ = resp.Body.Close()
			}
		}()
	}
	dlWG.Wait()
	close(doneDL)
	dlCancel()
	dlElapsed := math.Max(time.Since(dlStart).Seconds(), 0.1)
	totalDL := atomic.LoadInt64(&dlBytes)
	dlMbps := round2(float64(totalDL) * 8.0 / (dlElapsed * 1_000_000.0))

	// 3. Parallel Upload (2 streams, 6s window)
	ulCtx, ulCancel := context.WithTimeout(ctx, 6*time.Second)
	var ulBytes int64
	ulChunk := make([]byte, 2*1024*1024) // 2MB random chunk
	_, _ = rand.Read(ulChunk)
	ulStart := time.Now()
	var ulWG sync.WaitGroup
	doneUL := make(chan struct{})
	go func() {
		ticker := time.NewTicker(400 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-doneUL:
				return
			case <-ticker.C:
				el := time.Since(ulStart).Seconds()
				if el > 0.2 && onProgress != nil {
					mbps := float64(atomic.LoadInt64(&ulBytes)) * 8.0 / (el * 1_000_000.0)
					pct := 60.0 + math.Min(1.0, el/6.0)*38.0
					onProgress(protocol.SpeedtestProgress{
						Phase:       "upload",
						ProgressPct: round1(pct),
						CurrentMbps: round2(mbps),
						PingMs:      pingMs,
						Message:     fmt.Sprintf("VPS 直连上行 %.1f Mbps", mbps),
					})
				}
			}
		}
	}()

	for i := 0; i < 2; i++ {
		ulWG.Add(1)
		go func() {
			defer ulWG.Done()
			for ulCtx.Err() == nil {
				req, _ := http.NewRequestWithContext(ulCtx, http.MethodPost, base+"/speedtest/upload", bytes.NewReader(ulChunk))
				req.Header.Set("Content-Type", "application/octet-stream")
				req.Header.Set("X-Node-ID", nodeID)
				req.Header.Set("X-Node-Secret", nodeSecret)
				resp, err := client.Do(req)
				if err != nil {
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					atomic.AddInt64(&ulBytes, int64(len(ulChunk)))
				}
			}
		}()
	}
	ulWG.Wait()
	close(doneUL)
	ulCancel()
	ulElapsed := math.Max(time.Since(ulStart).Seconds(), 0.1)
	totalUL := atomic.LoadInt64(&ulBytes)
	ulMbps := round2(float64(totalUL) * 8.0 / (ulElapsed * 1_000_000.0))

	if totalDL == 0 && totalUL == 0 {
		return failedResult(taskID, cmd, started, "VPS 直连测速未传输任何数据")
	}

	rawObj := map[string]any{
		"engine":        "http_direct",
		"target":        base,
		"ping_rtts_ms":  rtts,
		"download_mbps": dlMbps,
		"upload_mbps":   ulMbps,
		"bytes_rx":      totalDL,
		"bytes_tx":      totalUL,
	}
	rawBytes, _ := json.Marshal(rawObj)

	return protocol.SpeedtestResult{
		TaskID:         taskID,
		Status:         protocol.TaskSuccess,
		Engine:         protocol.EngineHTTPDirect,
		Interface:      cmd.Interface,
		DownloadMbps:   dlMbps,
		UploadMbps:     ulMbps,
		PingMs:         pingMs,
		JitterMs:       jitterMs,
		BytesRx:        totalDL,
		BytesTx:        totalUL,
		ServerName:     "管理端 VPS 直连靶机",
		ServerLocation: base,
		RawJSON:        string(rawBytes),
		TestedAt:       time.Now().UTC().Format(time.RFC3339),
	}
}

func calcPingAndJitter(rtts []float64) (float64, float64) {
	if len(rtts) == 0 {
		return 0, 0
	}
	sum := 0.0
	for _, v := range rtts {
		sum += v
	}
	avg := sum / float64(len(rtts))
	if len(rtts) == 1 {
		return round2(avg), 0
	}
	diffSum := 0.0
	for i := 1; i < len(rtts); i++ {
		diffSum += math.Abs(rtts[i] - rtts[i-1])
	}
	return round2(avg), round2(diffSum / float64(len(rtts)-1))
}

// extractOoklaStderrError strips Ookla CLI's verbose EULA/GDPR license notice banner
// and extracts the actual concise error line (capped at 240 runes).
func extractOoklaStderrError(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	inBanner := false
	var candidates []string
	var errorLines []string

	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		if strings.Trim(t, "=") == "" && len(t) >= 10 {
			inBanner = !inBanner
			continue
		}
		low := strings.ToLower(t)
		if idx := strings.Index(low, "[error]"); idx >= 0 {
			msg := strings.TrimSpace(t[idx+len("[error]"):])
			if msg != "" {
				errorLines = append(errorLines, msg)
			}
			continue
		}
		if inBanner {
			continue
		}
		if strings.Contains(low, "you may only use this speedtest") ||
			strings.Contains(low, "end user license agreement") ||
			strings.Contains(low, "license acceptance recorded") ||
			strings.Contains(low, "speedtest.net/about/") ||
			strings.Contains(low, "gdpr") {
			continue
		}
		candidates = append(candidates, t)
	}

	out := ""
	if len(errorLines) > 0 {
		out = errorLines[len(errorLines)-1]
	} else if len(candidates) > 0 {
		out = candidates[len(candidates)-1]
	}
	out = strings.Join(strings.Fields(out), " ")
	if runes := []rune(out); len(runes) > 240 {
		out = string(runes[:240]) + "..."
	}
	return out
}
