package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"openwrt-speedhub/internal/protocol"
)

var (
	selfHashOnce sync.Once
	selfHashVal  string
)

// SelfGoArch maps runtime.GOARCH to the management server's agent binary naming convention.
func SelfGoArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "amd64"
	case "arm64":
		return "arm64"
	case "arm":
		return "armv7"
	default:
		return runtime.GOARCH
	}
}

// SelfSHA256 computes and caches the SHA-256 digest of the running agent binary.
func SelfSHA256() string {
	selfHashOnce.Do(func() {
		exe, err := os.Executable()
		if err != nil {
			return
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		f, err := os.Open(exe)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return
		}
		selfHashVal = hex.EncodeToString(h.Sum(nil))
	})
	return selfHashVal
}

// UpdateProgressCallback streams OTA update progress frames back to the management server.
type UpdateProgressCallback func(protocol.AgentUpdateProgress)

// PerformSelfUpdate safely downloads, verifies (SHA-256 + --version smoke check),
// atomically replaces the current binary, and hot-execs into the new version in-place.
func PerformSelfUpdate(
	parentCtx context.Context,
	cmd protocol.AgentUpdateCommand,
	httpBase string,
	onProgress UpdateProgressCallback,
	beforeExec func(),
) error {
	if err := cmd.Validate(); err != nil {
		return fmt.Errorf("更新参数校验失败: %w", err)
	}

	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("无法定位当前程序路径: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exePath); err == nil {
		exePath = resolved
	}

	arch := SelfGoArch()
	downloadURL := strings.TrimRight(httpBase, "/") + "/downloads/speedhub-agent-linux-" + arch

	emit := func(phase string, pct float64, msg string) {
		if onProgress != nil {
			onProgress(protocol.AgentUpdateProgress{
				Phase:       phase,
				ProgressPct: pct,
				Message:     msg,
			})
		}
	}

	emit("downloading", 10, fmt.Sprintf("正在下载新版 Agent (%s)...", arch))

	ctx, cancel := context.WithTimeout(parentCtx, 90*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return fmt.Errorf("构造下载请求失败: %w", err)
	}
	req.Header.Set("User-Agent", "SpeedHub-Agent/"+AgentVersion)

	client := &http.Client{Timeout: 90 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载新版 Agent 失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("管理端返回异常状态码: %d", resp.StatusCode)
	}

	// Stage in the same directory as exePath so os.Rename is atomic on the same filesystem.
	tmpPath := exePath + ".new"
	_ = os.Remove(tmpPath)
	outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("创建临时文件失败 (%s): %w", tmpPath, err)
	}

	cleanupTmp := func() {
		_ = outFile.Close()
		_ = os.Remove(tmpPath)
	}

	const maxBinarySize = 64 * 1024 * 1024 // 64MB hard cap
	hasher := sha256.New()
	reader := io.LimitReader(resp.Body, maxBinarySize)
	totalLen := resp.ContentLength
	var downloaded int64
	buf := make([]byte, 32*1024)
	lastEmit := time.Now()

	for {
		n, rerr := reader.Read(buf)
		if n > 0 {
			if _, werr := outFile.Write(buf[:n]); werr != nil {
				cleanupTmp()
				return fmt.Errorf("写入临时文件失败: %w", werr)
			}
			_, _ = hasher.Write(buf[:n])
			downloaded += int64(n)
			if time.Since(lastEmit) >= 350*time.Millisecond {
				pct := 35.0
				if totalLen > 0 {
					pct = 10.0 + float64(downloaded)/float64(totalLen)*55.0
				}
				emit("downloading", round1(pct), fmt.Sprintf("已下载 %.1f MB", float64(downloaded)/(1024*1024)))
				lastEmit = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			cleanupTmp()
			return fmt.Errorf("下载中断: %w", rerr)
		}
	}

	if err := outFile.Sync(); err != nil {
		cleanupTmp()
		return fmt.Errorf("同步文件失败: %w", err)
	}
	if err := outFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("关闭临时文件失败: %w", err)
	}

	// 1. Strict SHA-256 verification
	emit("verifying", 72, "正在校验 SHA-256 完整性...")
	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if gotSHA != cmd.ExpectedSHA256 {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("SHA-256 校验失败 (got %.12s != want %.12s)", gotSHA, cmd.ExpectedSHA256)
	}

	if err := os.Chmod(tmpPath, 0o755); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("设置可执行权限失败: %w", err)
	}

	// 2. Smoke-test the downloaded binary before touching the live executable
	emit("verifying", 82, "SHA-256 通过，正在执行启动自检...")
	smokeCtx, smokeCancel := context.WithTimeout(parentCtx, 5*time.Second)
	out, smokeErr := exec.CommandContext(smokeCtx, tmpPath, "--version").CombinedOutput()
	smokeCancel()
	if smokeErr != nil || !strings.Contains(string(out), "speedhub-agent") {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("新版本冒烟自检失败: %v (%s)", smokeErr, strings.TrimSpace(string(out)))
	}

	// 3. Atomic replacement on Linux/OpenWrt (safe even while current inode executes)
	emit("replacing", 90, "自检通过，正在原子替换可执行文件...")
	if err := os.Rename(tmpPath, exePath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("替换可执行文件失败: %w", err)
	}

	emit("restarting", 96, "替换完成，正在原地热切换并重连...")
	if beforeExec != nil {
		beforeExec()
	}

	log.Printf("[agent] OTA updated to %s (sha256=%.12s), executing in-place handoff...", strings.TrimSpace(string(out)), gotSHA)
	if err := syscall.Exec(exePath, os.Args, os.Environ()); err != nil {
		log.Printf("[agent] syscall.Exec failed (%v), exiting for service manager restart", err)
		os.Exit(1)
	}
	return nil
}
