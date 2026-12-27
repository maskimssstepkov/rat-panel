//go:build !windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

func setDPIAware() {}

func platformOS() string {
	if runtime.GOOS == "linux" {
		if b, err := os.ReadFile("/etc/os-release"); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(line, "PRETTY_NAME=") {
					return strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"`)
				}
			}
		}
	}
	return runtime.GOOS + "/" + runtime.GOARCH
}

func memoryInfo() (uint64, uint64) {
	var total, avail uint64
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, _ := strconv.ParseUint(fields[1], 10, 64)
		switch fields[0] {
		case "MemTotal:":
			total = v * 1024
		case "MemAvailable:":
			avail = v * 1024
		}
	}
	return total, avail
}

func isAdmin() bool {
	return os.Geteuid() == 0
}

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "sh", "-c", command)
}

func listProcesses() string {
	cmd := exec.Command("ps", "aux")
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return err.Error()
	}
	return string(out)
}

func takeScreenshot() ([]byte, error) {
	w, h := 640, 360
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(x * 255 / w),
				G: uint8(y * 255 / h),
				B: 90,
				A: 255,
			})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func clipboardTool() string {
	for _, tool := range []string{"wl-paste", "xclip", "xsel"} {
		if p, err := exec.LookPath(tool); err == nil {
			return p
		}
	}
	return ""
}

func clipboardGet() (string, error) {
	if p, err := exec.LookPath("wl-paste"); err == nil {
		out, err := exec.Command(p, "--no-newline").Output()
		return string(out), err
	}
	if p, err := exec.LookPath("xclip"); err == nil {
		out, err := exec.Command(p, "-selection", "clipboard", "-o").Output()
		return string(out), err
	}
	if p, err := exec.LookPath("xsel"); err == nil {
		out, err := exec.Command(p, "--clipboard", "--output").Output()
		return string(out), err
	}
	return "", errors.New("буфер обмена недоступен на этой платформе")
}

func clipboardSet(text string) error {
	cmdName := ""
	args := []string{}
	switch {
	case hasTool("wl-copy"):
		cmdName = "wl-copy"
	case hasTool("xclip"):
		cmdName, args = "xclip", []string{"-selection", "clipboard"}
	case hasTool("xsel"):
		cmdName, args = "xsel", []string{"--clipboard", "--input"}
	default:
		return errors.New("буфер обмена недоступен на этой платформе")
	}
	cmd := exec.Command(cmdName, args...)
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func hasTool(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func doPower(action string) error {
	switch action {
	case "lock":
		if hasTool("loginctl") {
			return exec.Command("loginctl", "lock-session").Run()
		}
		if hasTool("xdg-screensaver") {
			return exec.Command("xdg-screensaver", "lock").Run()
		}
		return errors.New("блокировка недоступна")
	case "sleep":
		return exec.Command("systemctl", "suspend").Run()
	case "shutdown":
		return exec.Command("shutdown", "-h", "now").Run()
	case "restart":
		return exec.Command("shutdown", "-r", "now").Run()
	case "logoff":
		return errors.New("выход из сеанса недоступен")
	}
	return fmt.Errorf("unknown action: %s", action)
}

func singleInstance() bool {
	return true
}

func tryElevate() {}

func installPersistence() {}

func platformDetails() map[string]any {
	details := map[string]any{
		"cpu_model": runtime.GOARCH,
	}
	if b, err := os.ReadFile("/proc/uptime"); err == nil {
		fields := strings.Fields(string(b))
		if len(fields) > 0 {
			if f, err := strconv.ParseFloat(fields[0], 64); err == nil {
				details["system_uptime_s"] = int64(f)
			}
		}
	}
	return details
}
