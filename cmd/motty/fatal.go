//go:build darwin || windows || linux

package main

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"

	"github.com/vivaui/viva/app"
	"motty/internal/buildinfo"
	"motty/internal/crashlog"
	"motty/internal/datadir"
	"motty/internal/i18n"
)

// logSession is the open log and crash report of this run. It is nil until the
// process has become the one that owns the data directory.
var logSession *crashlog.Session

// logDirectory is where this run keeps its log and crash reports.
func logDirectory() string {
	dir := datadir.Current().Dir
	if dir == "" {
		var err error
		if dir, err = defaultDataDir(); err != nil {
			return ""
		}
	}
	if elevatedRun {
		// The user's copy may be running and owns the files of its own directory:
		// opening them again would take its live crash report for a past one.
		return filepath.Join(crashlog.Dir(dir), "elevated")
	}
	return crashlog.Dir(dir)
}

// logWriters forwards each write to every destination and ignores per-writer
// errors. On Windows, a GUI process without a console has an invalid stderr
// handle, which makes io.MultiWriter stop before reaching later writers.
type logWriters []io.Writer

func (writers logWriters) Write(p []byte) (int, error) {
	for _, writer := range writers {
		if writer != nil {
			_, _ = writer.Write(p)
		}
	}
	return len(p), nil
}

func logOutput(writers ...io.Writer) io.Writer {
	out := make(logWriters, 0, len(writers))
	for _, writer := range writers {
		if writer != nil {
			out = append(out, writer)
		}
	}
	return out
}

// startLogging keeps what the program logs, and what the Go runtime prints when
// it dies, in the data directory. A Windows program has no standard error and a
// crashed one leaves no system report, so without these files a user can only
// say that it closed. A failure to open them is logged and costs nothing else.
func startLogging() {
	dir := logDirectory()
	if dir == "" {
		return
	}
	session, err := crashlog.Start(dir)
	if err != nil {
		log.Printf("motty: no log files: %v", err)
		return
	}
	logSession = session
	log.SetOutput(logOutput(os.Stderr, recentLog, session))
	app.SetFaultHandler(func(fault app.Fault) {
		log.Printf("motty: caught a panic in %s: %s\n%s", fault.Where, fault.Message, fault.Stack)
	})
	// A native fault (a graphics driver, a fast-fail) ends the process before
	// the Go runtime can write anything. Windows can keep a dump of it.
	switch dumps, err := app.EnableCrashDumps(`Motty\CrashDumps`); {
	case err == nil:
		log.Printf("motty: native crash dumps go to %s", dumps)
	case !errors.Is(err, app.ErrUnsupported):
		log.Printf("motty: no native crash dumps: %v", err)
	}
	if session.PreviousCrash != "" {
		log.Printf("motty: the previous run ended abnormally; report kept as %s", session.PreviousCrash)
	}
}

// previousCrash is the crash report the previous run left, if any.
func previousCrash() string {
	if logSession == nil {
		return ""
	}
	return logSession.PreviousCrash
}

// stopLogging ends the run cleanly, so the next one does not take it for a crash.
func stopLogging() { logSession.Close() }

type failureStage uint8

const (
	duringStartup failureStage = iota
	afterStartup
)

// fatal reports why the program cannot go on, in the log and in a message box,
// and ends the process. A graphical program that only writes to standard error
// has no way to say it: its window flickers and is gone.
func fatal(stage failureStage, err error) {
	log.Print(err)
	if os.Getenv("VIVA_HEADLESS") == "" {
		// Only a run that opened the log can say where it is. The claim comes
		// before startLogging, and a launch that fails there has written no
		// file: naming one would send the user after a log that is not there.
		logDir := ""
		if logSession != nil {
			logDir = logDirectory()
		}
		title, body := fatalText(launchLanguage(), stage, err, logDir)
		app.ShowFatalError(title, body)
	}
	stopLogging()
	os.Exit(1)
}

func fatalText(language i18n.Language, stage failureStage, err error, logDir string) (title, body string) {
	product := buildinfo.ProductName
	var logHint string
	switch language {
	case i18n.Russian:
		title = "Не удалось запустить " + product
		if stage == afterStartup {
			title = product + " неожиданно завершил работу"
		}
		logHint = "\n\nПапка с журналом:\n%s\nПриложите файл motty.log к сообщению об ошибке."
	case i18n.Chinese:
		title = product + " 无法启动"
		if stage == afterStartup {
			title = product + " 意外退出"
		}
		logHint = "\n\n日志保存在:\n%s\n反馈问题时请附上其中的 motty.log。"
	case i18n.TraditionalChinese:
		title = product + " 無法啟動"
		if stage == afterStartup {
			title = product + " 意外結束"
		}
		logHint = "\n\n記錄儲存在：\n%s\n回報問題時請附上其中的 motty.log。"
	default:
		title = product + " could not start"
		if stage == afterStartup {
			title = product + " quit unexpectedly"
		}
		logHint = "\n\nThe log is kept in:\n%s\nPlease attach motty.log to a bug report."
	}
	body = err.Error()
	if logDir != "" {
		body += fmt.Sprintf(logHint, filepath.ToSlash(logDir))
	}
	return title, body
}

// crashNoticeFor gives the crash report of the previous run to the window that
// tells the user about it: the first one of this run.
func crashNoticeFor(place placement) string {
	if !place.rememberFrame {
		return ""
	}
	return previousCrash()
}
