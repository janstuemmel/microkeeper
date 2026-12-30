package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"strings"
	"time"
)

// Everything a tool returns ends up in the context of the chat, which is small
// and expensive. So the tools return little and say where to find the rest.
const (
	maxExecText = 32 << 10
	maxJobText  = 16 << 10
	maxReadText = 64 << 10
	maxLastLine = 200

	// Bytes of a command that are saved in the VM. Leaves space for the note.
	maxExecOutput = maxFile - 1<<10
)

// execText formats the result of a command. If the output is long, it returns
// the beginning and the end, and saves all of it to a file in the VM. The
// command does not have to run again, which could be slow or do harm.
func (s *Sessions) execText(ctx context.Context, key string, r *Result) string {
	text := validText(r.Output)
	if len(r.Output) > maxExecText {
		note := "write the output to a file to see all of it"
		path := "/tmp/exec-" + strings.ToLower(rand.Text()[:8]) + ".log"
		if err := s.WriteFile(ctx, key, path, withGap(r)); err == nil {
			note = "saved output: " + path
		} else {
			log.Printf("save output: %v", err)
		}
		start := wholeLines(r.Output[:maxExecText/2], false)
		end := wholeLines(r.Output[len(r.Output)-maxExecText/2:], true)
		left := len(r.Output) + r.Dropped - len(start) - len(end)
		text = fmt.Sprintf("%s[... %s left out, %s]\n%s", endLine(validText(start)), sizeText(left), note, validText(end))
	}
	return endLine(text) + fmt.Sprintf("[exit code %d]", r.ExitCode)
}

// withGap returns the output with a note where the middle was dropped.
func withGap(r *Result) []byte {
	if r.Dropped == 0 {
		return r.Output
	}
	half := len(r.Output) / 2
	note := fmt.Sprintf("\n[... %s dropped here ...]\n", sizeText(r.Dropped))
	return bytes.Join([][]byte{r.Output[:half], r.Output[half:]}, []byte(note))
}

// cutMiddle shortens data to an even limit by removing its middle.
func cutMiddle(data []byte, limit int) (rest []byte, dropped int) {
	if len(data) <= limit {
		return data, 0
	}
	dropped = len(data) - limit
	return append(data[:limit/2], data[len(data)-limit/2:]...), dropped
}

// wholeLines removes the incomplete line at the start or the end of data. A
// single long line stays as it is.
func wholeLines(data []byte, cutAtStart bool) []byte {
	if cutAtStart {
		if i := bytes.IndexByte(data, '\n'); i >= 0 && i < len(data)-1 {
			return data[i+1:]
		}
	} else if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
		return data[:i+1]
	}
	return data
}

func validText(data []byte) string {
	return strings.ToValidUTF8(string(data), "\uFFFD")
}

func endLine(text string) string {
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text
}

func sizeText(n int) string {
	if n < 1<<10 {
		return fmt.Sprintf("%d bytes", n)
	}
	return fmt.Sprintf("%d KB", n>>10)
}

// durationText writes 8h instead of 8h0m0s.
func durationText(d time.Duration) string {
	text := d.Round(time.Second).String()
	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}
	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}
	return text
}
