package web

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
)

// The browser never reveals real paths, so folders are chosen with a native
// dialog that the server opens on the same desktop.

var errNoPicker = errors.New("No folder dialog is available on this system (on Linux, install zenity or kdialog). Type the folder path instead.")

const pickerPrompt = "Choose a folder of .wabbajack files"

// pickFolder shows a native folder dialog and returns the chosen folder, or
// "" if it was cancelled.
func pickFolder(ctx context.Context) (string, error) {
	var cmds [][]string
	switch runtime.GOOS {
	case "windows":
		// An invisible topmost owner keeps the dialog in front of the browser.
		script := `Add-Type -AssemblyName System.Windows.Forms
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = '` + pickerPrompt + `'
$d.ShowNewFolderButton = $false
$owner = New-Object System.Windows.Forms.Form -Property @{TopMost = $true}
if ($d.ShowDialog($owner) -eq 'OK') { [Console]::OutputEncoding = [Text.Encoding]::UTF8; $d.SelectedPath }`
		cmds = [][]string{{"powershell", "-NoProfile", "-NonInteractive", "-STA", "-Command", script}}
	case "darwin":
		cmds = [][]string{{"osascript", "-e", "activate", "-e", `POSIX path of (choose folder with prompt "` + pickerPrompt + `")`}}
	default:
		cmds = [][]string{
			{"zenity", "--file-selection", "--directory", "--title=" + pickerPrompt},
			{"kdialog", "--getexistingdirectory", ".", "--title", pickerPrompt},
		}
	}
	for _, c := range cmds {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		var out, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, c[0], c[1:]...)
		cmd.Stdout, cmd.Stderr = &out, &stderr
		err := cmd.Run()
		if dir := strings.TrimRight(out.String(), "\r\n"); dir != "" {
			return dir, nil
		}
		// Cancelling exits with status 1 (or 0 on Windows) and prints nothing.
		var exit *exec.ExitError
		if err == nil || errors.As(err, &exit) && exit.ExitCode() == 1 {
			return "", nil
		}
		return "", errors.New("the folder dialog failed: " + strings.TrimSpace(err.Error()+" "+stderr.String()))
	}
	return "", errNoPicker
}
