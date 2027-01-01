package workbench

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"motty/internal/trzsz"
	"motty/internal/zmodem"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// File transfer over the terminal's own stream: ZMODEM (sz and rz) and TRZSZ
// (tsz and trz). A program on the other end starts it, and the terminal answers.
// Nothing moves until the user has agreed and chosen where files go or which
// files to send, except a receive the user chose to answer without asking,
// which goes to the default download folder. The other end never picks a path:
// names it sends are reduced to a file name inside the folder the user chose.

// transferHits is the place of the controls this file paints.
var transferHits = tree.Feature("transfer")

var (
	hitTransferDownloads = tree.ID(transferHits, "transfer-downloads")
	hitTransferChoose    = tree.ID(transferHits, "transfer-choose")
	hitTransferDecline   = tree.ID(transferHits, "transfer-decline")
	hitTransferClose     = tree.ID(transferHits, "transfer-close")
	hitTransferDismiss   = tree.ID(transferHits, "transfer-dismiss")
	hitTransferCancel    = tree.ID(transferHits, "transfer-cancel")
	// hitTransferProgress is the card's blank surface, which keeps a press from
	// reaching the page under the card.
	hitTransferProgress = tree.ID(transferHits, "transfer-progress")
	// hitTransferCancelFor is one cancel button per session, so two progress
	// cards do not share a click.
	hitTransferCancelFor = tree.Sub(transferHits, tree.Name("transfer-cancel-for"))
	// Cancel the current desktop transfer or dismiss a pending download.
	hitDesktopFileCancelFor = tree.Sub(transferHits, tree.Name("desktop-receive-cancel-for"))
	// hitDesktopReceiveAcceptFor receives the files a remote desktop's session
	// copied that were too large to be saved without asking, one per session.
	hitDesktopReceiveAcceptFor = tree.Sub(transferHits, tree.Name("desktop-receive-accept-for"))
)

// maxHeldTransferBytes bounds what is kept while the user decides: a sender
// repeats its first header until it is answered, so little is needed.
const maxHeldTransferBytes = 1 << 20

// transferQuiet is how long a running transfer may hear nothing before the
// engine is told to ask again.
const transferQuiet = 5 * time.Second

// maxSendFiles bounds one upload; maxSendSize is what a 32-bit position can name.
const (
	maxSendFiles = 200
	maxSendSize  = 1<<32 - 1
)

type transferPhase uint8

const (
	transferNone transferPhase = iota
	transferOffered
	transferRunning
	transferClosing // the transfer is over; the sender's closing "OO" is still to come
)

// transferProtocol is the stream protocol a transfer uses. ZMODEM is the zero
// value, so a transfer built for it reads as it always did.
type transferProtocol uint8

const (
	transferZmodem transferProtocol = iota
	transferTrzsz
)

// fileTransfer is one session's transfer. A window runs one per terminal.
type fileTransfer struct {
	phase     transferPhase
	sessionID uint32
	sending   bool
	protocol  transferProtocol
	trigger   trzsz.Trigger
	// saveDir is where a TRZSZ download goes. Its receiver writes the files
	// itself, so there is no folderTarget to ask.
	saveDir string
	// held is what the other end has sent since it began, kept for the engine.
	held       []byte
	engine     zmodem.Engine
	lastActive time.Duration
	closedAt   time.Duration
	// out receives into a folder; sources are the files being sent.
	target  *folderTarget
	sources []*os.File
	// progress is what the card shows, refreshed as bytes move.
	progress zmodem.Progress
	// progressSlot is the newest progress the transfer goroutine published.
	// Nil until the transfer is running.
	progressSlot *progressSlot
	// ownsRead is set while that goroutine is the only reader of the shell.
	ownsRead bool
	// loop is the goroutine's mailbox. The window sends it clocks, cancel and stop.
	loop *transferLoop
	// tunnel carries a trzsz transfer beside the shell (see transfer_tunnel.go).
	// While it does, the terminal's output is the screen's, not the transfer's.
	tunnel               *tunnelShell
	dialogError          string
	dialogErrorSelection ui.TextSelectionState // what the user selected of dialogError, to copy it
	// sizeText and doneText are built when the numbers change, not per paint.
	text transferText
	rate terminalTransferRate
}

type transferText struct {
	done, size int64
	line       string
}

// choosesDirectly reports whether an offer is answered by the system file
// picker alone. Sending needs no confirmation first: picking files is the
// consent, and cancelling the picker declines. Once the picker has failed the
// offer falls back to the dialog, which shows the error.
func (transfer *fileTransfer) choosesDirectly() bool {
	return transfer.phase == transferOffered && transfer.sending && transfer.dialogError == ""
}

// transferBusy reports whether a file transfer owns this shell, whether the
// remote program is still being started or bytes are already moving. An armed
// rz/sz job holds the shell the same way a running engine does.
func (session *Session) transferBusy() bool {
	return session.transfer.phase != transferNone || session.rzsz != nil
}

// zmodem signatures of the first header each side sends: a sender asks to send
// (ZRQINIT), a receiver says it is ready (ZRINIT).
var (
	zmodemSignatureSend    = []byte("**\x18B00")
	zmodemSignatureReceive = []byte("**\x18B01")
)

// trzszCandidate reports whether the bytes could hold the word a TRZSZ
// announcement contains or the start of a split one. It keeps a scan of every
// read from allocating unless the word is really there.
func trzszCandidate(tail, rx []byte) bool {
	probe := []byte("TRZSZ")
	if bytes.Contains(rx, probe) || bytes.Contains(tail, probe) {
		return true
	}
	for at := 1; at < len(probe); at++ {
		if len(tail) < at || len(rx) < len(probe)-at {
			continue
		}
		if bytes.Equal(tail[len(tail)-at:], probe[:at]) && bytes.Equal(rx[:len(probe)-at], probe[at:]) {
			return true
		}
	}
	return false
}

// splitTransferStart looks for the start of a transfer in data, with the last
// bytes of the output before it in tail. It returns where the transfer begins in
// data (or -1), and whether this is a receive (the other end sends).
func splitTransferStart(tail, data []byte) (index int, receiving bool) {
	combined := make([]byte, 0, len(tail)+len(data))
	combined = append(append(combined, tail...), data...)
	if at := bytes.Index(combined, zmodemSignatureSend); at >= 0 {
		receiving, index = true, at
	} else if at := bytes.Index(combined, zmodemSignatureReceive); at >= 0 {
		receiving, index = false, at
	} else {
		return -1, false
	}
	if index < len(tail) {
		index = 0 // the first bytes were already shown; the rest of the header starts here
	} else {
		index -= len(tail)
	}
	return index, receiving
}

// scanTransfer is run on shell output before it reaches the screen. It returns
// the part that belongs to the screen; the rest has been taken by a transfer.
func (state *State) scanTransfer(session *Session, rx []byte) []byte {
	t := session.term
	transfer := &session.transfer
	if transfer.phase != transferNone {
		return state.feedTransfer(session, rx)
	}
	// TRZSZ announces itself in text before it sends a protocol byte, and the
	// announcement can be cut between two reads like a header. Its one word is
	// checked before the buffer is joined, so ordinary output keeps its fast
	// path. The announcement is looked for first: its bytes must not reach the
	// screen, and its line must not be mistaken for a shell prompt.
	if trzszCandidate(t.zmodemTail, rx) {
		tailLen := len(t.zmodemTail)
		combined := make([]byte, 0, tailLen+len(rx))
		combined = append(append(combined, t.zmodemTail...), rx...)
		if start, end, trigger, ok, more := trzsz.MatchTrigger(combined); ok || more {
			if more {
				// The line is cut between reads. What arrived is shown, as a cut
				// ZMODEM header is, and the whole announcement so far is kept so
				// the next read can complete and swallow it.
				t.zmodemTail = append(t.zmodemTail[:0], combined[start:]...)
				return rx
			}
			t.zmodemTail = t.zmodemTail[:0]
			from := start - tailLen
			if from < 0 {
				from = 0
			}
			to := end - tailLen
			if to < 0 {
				to = 0
			}
			if to > len(rx) {
				to = len(rx)
			}
			*transfer = fileTransfer{
				phase: transferOffered, sessionID: session.ID,
				protocol: transferTrzsz, trigger: trigger, sending: trigger.Sending(),
			}
			// Anything after the announcement line belongs to the transfer; the
			// remote writes nothing before it has the answer, so this is
			// normally empty.
			transfer.held = append(transfer.held, rx[to:]...)
			if session.term != nil {
				// The remote program is reading its standard input, not a shell.
				session.term.transferHoldsInput = true
			}
			state.offerTransfer(session)
			// The remote saved the cursor where it wrote the announcement and
			// uses it again for its final line. Keep that mark without showing
			// the announcement itself.
			out := append(make([]byte, 0, from+3), rx[:from]...)
			out = append(out, "\x1b[s"...)
			return out
		}
	}
	// Every ZMODEM signature has a ZDLE in it, so output without one (nearly all
	// of it) costs one scan and nothing else. Another tab's transfer does not
	// hide a header on this one: each shell has its own stream.
	index, receiving := -1, false
	if bytes.IndexByte(rx, 0x18) >= 0 || bytes.IndexByte(t.zmodemTail, 0x18) >= 0 {
		index, receiving = splitTransferStart(t.zmodemTail, rx)
	}
	if index < 0 {
		// Keep the last bytes in case a header or an announcement is cut
		// between two reads.
		keep := trzsz.TailSize
		if keep < 5 {
			keep = 5
		}
		if len(rx) >= keep {
			t.zmodemTail = append(t.zmodemTail[:0], rx[len(rx)-keep:]...)
		} else {
			t.zmodemTail = append(t.zmodemTail, rx...)
			if extra := len(t.zmodemTail) - keep; extra > 0 {
				t.zmodemTail = append(t.zmodemTail[:0], t.zmodemTail[extra:]...)
			}
		}
		return rx
	}
	t.zmodemTail = t.zmodemTail[:0]
	*transfer = fileTransfer{phase: transferOffered, sessionID: session.ID, sending: !receiving}
	transfer.held = append(transfer.held, rx[index:]...)
	if state.startArmedRZSZ(session, receiving) {
		return rx[:index]
	}
	state.offerTransfer(session)
	return rx[:index]
}

// feedTransfer routes output to the transfer of its session.
func (state *State) feedTransfer(session *Session, rx []byte) []byte {
	transfer := &session.transfer
	if transfer.tunnel != nil {
		return rx
	}
	switch transfer.phase {
	case transferOffered:
		if len(transfer.held)+len(rx) > maxHeldTransferBytes {
			state.declineTransfer(session)
			return nil
		}
		transfer.held = append(transfer.held, rx...)
		return nil
	case transferRunning, transferClosing:
		if zmodemDetailEnabled() && len(rx) > 0 {
			log.Printf("motty: zmodem: session %d %s read %d bytes %s", session.ID, time.Now().Format("15:04:05.000"), len(rx), zmodemHexPrefix(rx))
		}
		transfer.lastActive = state.now()
		transfer.engine.Feed(rx)
		state.afterTransferFeed(session)
		if transfer.phase == transferNone {
			return state.takeTransferLeftover(session)
		}
	}
	return nil
}

// errTransferOutputRefused is a transfer whose protocol bytes the shell would
// not take: the shell has ended, or its input backlog is full.
var errTransferOutputRefused = errors.New("the shell would not take the transfer's bytes")

// afterTransferFeed sends what the engine produced and notices its end.
func (state *State) afterTransferFeed(session *Session) {
	transfer := &session.transfer
	engine := transfer.engine
	if out := engine.TakeOutput(nil); len(out) > 0 {
		if zmodemDetailEnabled() {
			log.Printf("motty: zmodem: session %d %s write %d bytes %s", session.ID, time.Now().Format("15:04:05.000"), len(out), zmodemHexPrefix(out))
		}
		var shell Shell = session.term.shell
		if transfer.tunnel != nil {
			shell = transfer.tunnel
		}
		if shell == nil || !shell.Write(out) {
			// The engine has already counted these bytes as sent. Going on would
			// only drift away from a peer that never receives them, until it
			// gives up: the transfer fails here instead.
			log.Printf("motty: zmodem: session %d: the shell refused %d bytes", session.ID, len(out))
			engine.Abort(errTransferOutputRefused)
		}
	}
	transfer.progress = engine.Progress()
	state.noteRZSZ(session)
	if engine.Finished() && transfer.phase == transferRunning {
		transfer.phase, transfer.closedAt = transferClosing, state.now()
		state.releaseTransferModal(session)
		state.reportTransfer(session)
	}
	if engine.Settled() {
		state.endTransfer(session)
	}
	// The progress above is the newest the engine has, and the desktop's bar
	// follows this transfer as it follows the file panels'.
	state.reportTransferProgress()
}

// takeTransferLeftover is the output that followed the end of the transfer.
func (state *State) takeTransferLeftover(session *Session) []byte {
	if session == nil || session.term == nil {
		return nil
	}
	leftover := session.term.transferLeftover
	session.term.transferLeftover = nil
	return leftover
}

// reportTransfer tells the terminal and the status line how the transfer ended.
func (state *State) reportTransfer(session *Session) {
	transfer, m := &session.transfer, state.messages.Tools
	engine := transfer.engine
	var line string
	switch err := engine.Err(); {
	case err == nil && transfer.sending:
		line = fmt.Sprintf(m.TransferSentFmt, engine.Progress().Files)
	case err == nil:
		directory := transfer.saveDir
		if transfer.target != nil {
			directory = transfer.target.dir
		}
		files := engine.Progress().Files
		line = fmt.Sprintf(m.TransferReceivedFmt, files, directory)
		if target := transfer.target; target != nil && files > 0 {
			location, open := directory, state.openLocalFolder
			if files == 1 {
				switch {
				case session.rzsz != nil:
					location, open = session.rzsz.localPath, state.revealTransferPath
				case target.committed != "":
					location, open = target.committed, state.revealTransferPath
				case target.current != nil:
					location, open = target.current.Name(), state.revealTransferPath
				}
			}
			state.fileNotices.showAction(fileNotice{title: filepath.Base(location), detail: line, kind: components.ToastSuccess,
				actionLabel: state.messages.Transfers.ShowInFolder, onAction: func() { open(location) }})
		}
	case errors.Is(err, zmodem.ErrCancelled):
		line = m.TransferCancelled
	default:
		line = fmt.Sprintf(m.TransferFailedFmt, err)
	}
	if engine.Err() != nil && transfer.target != nil {
		transfer.target.discard()
	}
	session.term.say(sgrMuted, "\r\n"+line)
	state.status = line
	log.Printf("motty: zmodem: session %d: %s", session.ID, line)
	// The engine keeps the last frames in memory for the connection log. A
	// failed transfer writes them here too, because that log is the record
	// left after the window is gone.
	if engine.Err() != nil {
		state.logTransferTrace(session)
	}
}

// logTransferTrace writes where a failed transfer stood and the frames still
// remembered. A long send only keeps the newest ones.
func (state *State) logTransferTrace(session *Session) {
	engine := session.transfer.engine
	if engine == nil {
		return
	}
	progress := engine.Progress()
	log.Printf("motty: zmodem: session %d file %q size=%d done=%d", session.ID, progress.Name, progress.Size, progress.Done)
	tracer, ok := engine.(zmodem.Tracer)
	if !ok {
		return
	}
	for _, line := range tracer.Trace() {
		log.Printf("motty: zmodem: session %d: %s", session.ID, line)
	}
}

// endTransfer lets go of everything a transfer held.
func (state *State) endTransfer(session *Session) {
	if session == nil || session.transfer.phase == transferNone {
		return
	}
	session.transfer.ownsRead = false
	// The tunnel goes first: a write to it can be waiting on a remote that
	// stopped reading, and closing it frees the loop so stop returns.
	if tunnel := session.transfer.tunnel; tunnel != nil {
		tunnel.Close()
	}
	if loop := session.transfer.loop; loop != nil {
		session.transfer.loop = nil
		loop.stop()
	}
	state.releaseTransferInput(session)
	state.finishRZSZ(session)
	// Clear this session before the next offer is chosen. A dialog that was
	// waiting on another tab must not be handed back to the transfer that just
	// ended, and closing that tab must not dismiss the one that takes its place.
	transfer := session.transfer
	if tracer, ok := transfer.engine.(zmodem.Tracer); ok {
		session.lastTransferTrace = tracer.Trace()
	}
	session.transfer = fileTransfer{}
	if transfer.engine != nil {
		if session.term != nil {
			session.term.transferLeftover = append(session.term.transferLeftover[:0], transfer.engine.Leftover()...)
		}
		transfer.engine.Close()
	}
	if transfer.target != nil {
		transfer.target.close()
	}
	for _, file := range transfer.sources {
		file.Close()
	}
	state.releaseTransferModal(session)
	// A transfer can end without another byte arriving (declined, abandoned,
	// or cancelled), and the desktop's bar has to hear about that too.
	state.reportTransferProgress()
}

// pumpTransfer is run on every wake: it asks again when a transfer has gone
// quiet, and stops waiting for a closing "OO" that never comes.
func (state *State) pumpTransfer() {
	state.watchRZSZ()
	for index := range state.sessions {
		state.pumpSessionTransfer(&state.sessions[index])
	}
}

func (state *State) pumpSessionTransfer(session *Session) {
	transfer := &session.transfer
	if transfer.ownsRead || transfer.loop != nil {
		state.publishTransferProgress(session)
		state.noteRZSZ(session)
		if transfer.loop != nil && (transfer.phase == transferRunning || transfer.phase == transferClosing) {
			// The loop reads the same clock as the rest of the window. A wake
			// is how a test's jumped time, or a quiet stretch, reaches it.
			transfer.loop.wake()
		}
		return
	}
	if transfer.phase == transferNone {
		return
	}
	if session.term == nil || session.term.shell == nil {
		state.abandonTransfer(session)
		return
	}
	now := state.now()
	switch transfer.phase {
	case transferOffered:
		if transfer.choosesDirectly() && state.modal == modalNone {
			state.pickFilesToSend(session)
		}
	case transferRunning:
		if now-transfer.lastActive >= transferQuiet {
			transfer.lastActive = now
			transfer.engine.Timeout()
			state.afterTransferFeed(session)
		}
	case transferClosing:
		if now-transfer.closedAt >= time.Second {
			state.endTransfer(session)
		}
	}
}

// abandonTransfer drops a transfer whose terminal has gone.
func (state *State) abandonTransfer(session *Session) {
	if session == nil {
		return
	}
	// The loop goroutine drives the engine until it stops; Abort and discard
	// below must not run beside it. A tunnel is closed first so a write that
	// waits on it cannot keep the loop from stopping.
	if tunnel := session.transfer.tunnel; tunnel != nil {
		tunnel.Close()
	}
	if loop := session.transfer.loop; loop != nil {
		session.transfer.loop = nil
		session.transfer.ownsRead = false
		loop.stop()
	}
	if session.transfer.target != nil {
		session.transfer.target.discard()
	}
	if session.transfer.protocol == transferTrzsz && session.transfer.engine != nil {
		// The transfer cannot continue without its stream. A TRZSZ receiver
		// removes the tree it created; a finished transfer keeps its files.
		session.transfer.engine.Abort(errors.New("the shell ended"))
	}
	if session.rzsz != nil && session.rzsz.reason == nil {
		session.rzsz.reason = errors.New("the shell ended")
	}
	state.endTransfer(session)
}

// releaseTransferModal closes the offer dialog when it belongs to this session,
// then shows the next one that is waiting.
func (state *State) releaseTransferModal(session *Session) {
	if state.modal != modalFileTransfer || session == nil || state.modalSession != session.ID {
		return
	}
	state.closeModal()
	state.showNextPrompt()
}

// declineTransfer turns an offer down: the other end is told to stop.
func (state *State) declineTransfer(session *Session) {
	if session != nil && session.term != nil {
		if session.term.shell != nil {
			if session.transfer.protocol == transferTrzsz {
				// A TRZSZ offer is answered, not interrupted: the remote
				// program is waiting for the same exchange a transfer starts
				// with, so it can close itself instead of timing out.
				if out, err := trzsz.Decline(session.transfer.trigger); err == nil {
					session.term.shell.Write(out)
				}
			} else {
				session.term.shell.Write([]byte("\x18\x18\x18\x18\x18\x18\x18\x18\b\b\b\b\b\b\b\b\b\b"))
			}
		}
		session.term.transferLeftover = nil
	}
	state.endTransfer(session)
	state.status = state.messages.Tools.TransferDeclined
}

// startTransfer begins a transfer with the engine the user's choice made.
func (state *State) startTransfer(session *Session, engine zmodem.Engine) {
	transfer := &session.transfer
	transfer.engine, transfer.phase = engine, transferRunning
	transfer.sessionID = session.ID
	transfer.lastActive = state.now()
	if transfer.tunnel != nil {
		state.startTunnelTransfer(session)
		return
	}
	if trzszTransfer, ok := engine.(trzszEngine); ok && session.term != nil {
		if limited, ok := session.term.shell.(interface{ LargestWrite() int }); ok {
			trzszTransfer.SetLargestWrite(limited.LargestWrite())
		}
	}
	log.Printf("motty: zmodem: session %d started, sending=%v", session.ID, transfer.sending)
	state.attachZmodemDetail(session, engine)
	if session.term != nil {
		session.term.transferHoldsInput = true
	}
	// The progress card is not a dialog. Closing this session's offer must not
	// cancel a transfer that belongs to another tab.
	state.releaseTransferModal(session)
	held := transfer.held
	transfer.held = nil
	if session.term != nil && session.term.shell != nil {
		// Repeated start headers that arrived while the file or folder picker
		// blocked the window thread are still sitting in the shell's buffer.
		// Drain them before folding so only the newest copy reaches the engine.
		held = session.term.shell.Drain(held)
	}
	fed := held
	if transfer.protocol != transferTrzsz {
		fed = newestTransferStart(held, transfer.sending)
	}
	// TRZSZ has no repeating header to fold: what was held is the bytes that
	// followed the announcement, and the engine starts with its own answer to it.
	if session.term == nil || session.term.shell == nil {
		if zmodemDetailEnabled() && len(fed) > 0 {
			log.Printf("motty: zmodem: session %d %s read %d held bytes %s", session.ID, time.Now().Format("15:04:05.000"), len(fed), zmodemHexPrefix(fed))
		}
		engine.Feed(fed)
		state.afterTransferFeed(session)
		return
	}
	transfer.progressSlot = &progressSlot{}
	transfer.ownsRead = true
	state.runTransferLoop(session, session.term.shell, fed)
}

// runTransferLoop starts the goroutine that drives the transfer over shell.
func (state *State) runTransferLoop(session *Session, shell Shell, initial []byte) {
	transfer := &session.transfer
	transfer.loop = newTransferLoop(state, session, shell, initial)
	go transfer.loop.run()
	select {
	case <-transfer.loop.started:
	case <-transfer.loop.released:
	}
}

// startTunnelTransfer runs a transfer over its tunnel. The terminal keeps its
// output: the remote program writes none there while the tunnel is up, and
// the prompt that follows the transfer belongs on the screen. Its input stays
// held, so a key cannot reach a shell that is not reading.
func (state *State) startTunnelTransfer(session *Session) {
	transfer := &session.transfer
	log.Printf("motty: zmodem: session %d started over a tunnel, sending=%v", session.ID, transfer.sending)
	if session.term != nil {
		session.term.transferHoldsInput = true
	}
	state.releaseTransferModal(session)
	// What followed the announcement on the terminal is not the transfer's.
	if session.term != nil && len(transfer.held) > 0 {
		state.applyOutput(session, transfer.held)
	}
	transfer.held = nil
	transfer.progressSlot = &progressSlot{}
	// ownsRead stays false: the loop reads the tunnel, not the terminal, so the
	// window keeps reading and drawing the terminal (feedTransfer hands its
	// bytes back to the screen).
	state.runTransferLoop(session, transfer.tunnel, nil)
}

// attachZmodemDetail gives a ZMODEM engine a place to write one line per frame
// when the detail log is on. Other engines have nowhere to put it.
func (state *State) attachZmodemDetail(session *Session, engine zmodem.Engine) {
	setter, ok := engine.(interface{ SetDetail(func(string)) })
	if !ok {
		return
	}
	setter.SetDetail(state.zmodemDetail(session))
}

// zmodemDetail is the line writer for one session, or nil while the switch is off.
func (state *State) zmodemDetail(session *Session) func(string) {
	if state == nil || session == nil || !zmodemDetailEnabled() {
		return nil
	}
	id := session.ID
	return func(msg string) {
		log.Printf("motty: zmodem: session %d %s %s", id, time.Now().Format("15:04:05.000"), msg)
	}
}

// zmodemDetailEnabled is MOTTY_ZMODEM_TRACE. The lines are for a transfer that
// misbehaves; they are not a setting.
func zmodemDetailEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MOTTY_ZMODEM_TRACE"))) {
	case "1", "true", "on", "yes":
		return true
	default:
		return false
	}
}

// zmodemHexPrefix is the first 24 bytes of a chunk, so a frame is recognizable
// without writing a whole file into the log.
func zmodemHexPrefix(p []byte) string {
	n := min(len(p), 24)
	return hex.EncodeToString(p[:n])
}

// releaseTransferInput gives the shell back to the keyboard.
func (state *State) releaseTransferInput(session *Session) {
	if session != nil && session.term != nil {
		session.term.transferHoldsInput = false
	}
}

// clickRunningTransfer is a progress card's cancel. Each card names its session,
// and the single cancel hit still stops the only running transfer.
func (state *State) clickRunningTransfer(id gfx.ID) bool {
	session := state.runningTransferByHit(id)
	if session == nil || session.transfer.engine == nil {
		return false
	}
	state.cancelTransfer(session)
	return true
}

// cancelTransfer stops a started transfer. It ends on its own, at once or when
// the other end has answered what it had already been sent.
func (state *State) cancelTransfer(session *Session) {
	if loop := session.transfer.loop; loop != nil {
		loop.cancel()
		if tunnel := session.transfer.tunnel; tunnel != nil {
			// The cancel waits for the loop's current write, and a write to a
			// tunnel the remote stopped reading never returns. Give the loop
			// the time to tell the remote, then close the tunnel under it.
			time.AfterFunc(tunnelCancelGrace, func() {
				select {
				case <-loop.released:
				default:
					tunnel.Close()
				}
			})
		}
		return
	}
	session.transfer.engine.Cancel()
	state.afterTransferFeed(session)
}

func (state *State) runningTransferByHit(id gfx.ID) *Session {
	if n, ok := id.In(hitTransferCancelFor); ok && n > 0 {
		session, ok := state.sessionByIDPointer(uint32(n))
		if !ok || session.transfer.phase != transferRunning {
			return nil
		}
		return session
	}
	if id != hitTransferCancel {
		return nil
	}
	var found *Session
	for index := range state.sessions {
		if state.sessions[index].transfer.phase != transferRunning {
			continue
		}
		if found != nil {
			return nil
		}
		found = &state.sessions[index]
	}
	return found
}

// newestTransferStart keeps only the newest copy of the request that began the
// transfer, dropping the copies that piled up while the user was deciding.
// The other end repeats its request every few seconds until it is answered, and
// every copy but the last has already timed out on its side: answering them all
// tells it the same thing more than once, which a receiver takes for more files
// and a sender takes for readiness to send again, and the transfer loses step
// and waits out the other end's timeout. A request that was cut by the reading
// boundary may be the only copy, so nothing is dropped unless a whole second
// one has arrived.
func newestTransferStart(held []byte, sending bool) []byte {
	signature := zmodemSignatureSend // the other end runs sz: it asks to send
	if sending {
		signature = zmodemSignatureReceive // the other end runs rz: it is ready
	}
	newest := bytes.LastIndex(held, signature)
	if newest <= 0 || bytes.Index(held[:newest], signature) < 0 {
		return held
	}
	return held[newest:]
}

func (state *State) clickTransfer(id gfx.ID) {
	if state.modal != modalFileTransfer {
		return
	}
	session, ok := state.sessionByIDPointer(state.modalSession)
	if !ok || session.transfer.phase != transferOffered {
		state.closeModal()
		return
	}
	transfer := &session.transfer
	switch id {
	case hitTransferDecline, hitTransferClose, hitTransferDismiss:
		state.closeModal()
		state.declineTransfer(session)
		state.showNextPrompt()
	case hitTransferDownloads, hitTransferChoose:
		if transfer.sending {
			state.chooseFilesToSend(session)
		} else {
			state.chooseFolderToReceive(session, id == hitTransferDownloads)
		}
	}
}

func (state *State) chooseFolderToReceive(session *Session, downloads bool) {
	m := state.messages.Tools
	dir := ""
	if downloads {
		dir = state.downloadFolder()
		if dir != "" {
			if err := prepareDownloadDirectory(dir); err != nil {
				session.transfer.dialogError = fmt.Sprintf(m.FilesDownloadDirectoryUnavailableFmt, dir)
				return
			}
		}
	} else {
		chosen, err := state.options.OpenDirectory(app.OpenDirectoryOptions{Title: m.TransferChooseFolderTitle})
		if errors.Is(err, app.ErrCanceled) || err == nil && chosen == "" {
			return // still offered: the user may pick again or decline
		}
		if err != nil {
			session.transfer.dialogError = err.Error()
			return
		}
		dir = chosen
	}
	if dir == "" {
		session.transfer.dialogError = m.TransferNoDownloads
		return
	}
	engine := state.receiveEngine(session, dir)
	if engine == nil {
		return // the offer stays up and shows why it cannot start
	}
	state.closeModal()
	state.startTransfer(session, engine)
	state.showNextPrompt()
}

// offerTransfer raises a receive offer's dialog, or answers the offer into the
// default download folder when the user chose not to be asked.
func (state *State) offerTransfer(session *Session) {
	if state.receiveWithoutAsking() && !session.transfer.sending {
		state.startQuietReceive(session)
	}
	state.showNextPrompt()
}

// receiveWithoutAsking reports whether terminal receives may skip the offer
// dialog: the user asked for it and a default download folder is set.
func (state *State) receiveWithoutAsking() bool {
	return state.terminalReceiveQuiet && state.sftpDownloadDirectory != ""
}

// startQuietReceive answers a receive offer into the default download folder.
// A start that cannot happen leaves the reason on the offer, so the dialog that
// asks instead can say what went wrong.
func (state *State) startQuietReceive(session *Session) {
	transfer := &session.transfer
	dir := filepath.Clean(state.sftpDownloadDirectory)
	if err := prepareDownloadDirectory(dir); err != nil {
		transfer.dialogError = fmt.Sprintf(state.messages.Tools.FilesDownloadDirectoryUnavailableFmt, dir)
		return
	}
	engine := state.receiveEngine(session, dir)
	if engine == nil {
		return
	}
	state.startTransfer(session, engine)
}

// receiveEngine builds the engine that writes a receive into dir. When it
// cannot be built, the reason is left on the offer and the dialog asks.
func (state *State) receiveEngine(session *Session, dir string) zmodem.Engine {
	transfer := &session.transfer
	if transfer.protocol == transferTrzsz {
		tunnel := state.openTrzszTunnel(session, transfer.trigger)
		var engine *trzsz.Transfer
		var err error
		if tunnel != nil {
			engine, err = trzsz.NewReceiveOverTunnel(dir, transfer.trigger)
		} else {
			engine, err = trzsz.NewReceive(dir, transfer.trigger)
		}
		if err != nil {
			if tunnel != nil {
				tunnel.Close()
			}
			transfer.dialogError = err.Error()
			return nil
		}
		transfer.tunnel = tunnel
		transfer.saveDir = dir
		return trzszEngine{engine}
	}
	transfer.target = &folderTarget{dir: dir, overwrite: state.szOverwrite}
	return zmodem.NewReceiver(transfer.target)
}

// pickFilesToSend opens the file picker for an upload offer. Cancelling it
// declines the offer; a failure leaves the offer to the dialog.
func (state *State) pickFilesToSend(session *Session) {
	state.chooseFilesToSend(session)
	transfer := &session.transfer
	if transfer.phase != transferOffered {
		return
	}
	if transfer.dialogError != "" {
		state.showNextPrompt()
		return
	}
	state.declineTransfer(session)
	state.showNextPrompt()
}

func (state *State) chooseFilesToSend(session *Session) {
	if session.transfer.protocol == transferTrzsz {
		state.chooseTrzszFilesToSend(session)
		return
	}
	m := state.messages.Tools
	paths, err := state.options.OpenFiles(app.OpenFileOptions{Title: m.TransferChooseFilesTitle, AllowMultiple: true})
	if errors.Is(err, app.ErrCanceled) || err == nil && len(paths) == 0 {
		return
	}
	if err != nil {
		session.transfer.dialogError = err.Error()
		return
	}
	if len(paths) > maxSendFiles {
		session.transfer.dialogError = fmt.Sprintf(m.TransferTooManyFmt, maxSendFiles)
		return
	}
	var files []zmodem.SendFile
	var opened []*os.File
	fail := func(message string) {
		for _, file := range opened {
			file.Close()
		}
		session.transfer.dialogError = message
	}
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			fail(err.Error())
			return
		}
		opened = append(opened, file)
		info, err := file.Stat()
		switch {
		case err != nil:
			fail(err.Error())
			return
		case !info.Mode().IsRegular():
			fail(fmt.Sprintf(m.TransferNotFileFmt, filepath.Base(path)))
			return
		case info.Size() > maxSendSize:
			fail(fmt.Sprintf(m.TransferTooBigFmt, filepath.Base(path)))
			return
		}
		files = append(files, zmodem.SendFile{
			Name: filepath.Base(path), Size: info.Size(), ModTime: info.ModTime(), Mode: uint32(info.Mode().Perm()), Source: file,
		})
	}
	session.transfer.sources = opened
	state.closeModal()
	state.startTransfer(session, newTerminalUploadSender(session, files))
	state.showNextPrompt()
}

// defaultDownloadDirectory is the current account's Downloads folder. It need
// not exist yet: the first download can create it.
func defaultDownloadDirectory() string {
	home, _ := os.UserHomeDir()
	return downloadDirectoryFromPlaces(home, nativeSFTPLocalPlaces())
}

func downloadDirectoryFromPlaces(home string, places []sftpLocalPlace) string {
	for _, place := range places {
		if place.kind == localPlaceDownloads && validSFTPDownloadDirectory(place.path) {
			return filepath.Clean(place.path)
		}
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, "Downloads")
}

// downloadsDirectory is the user's Downloads folder, or empty when there is none.
func downloadsDirectory() string {
	dir := defaultDownloadDirectory()
	if dir == "" {
		return ""
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

// downloadFolder is the folder a download is saved in when the user does not
// pick one: the default download folder from the settings, else the system
// Downloads folder. Empty means neither is available.
func (state *State) downloadFolder() string {
	if directory := state.sftpDownloadDirectory; validSFTPDownloadDirectory(directory) {
		return filepath.Clean(directory)
	}
	return downloadsDirectory()
}

// downloadFolderLabel names that folder in the offer's button: its last path
// element, or the whole path when it has none.
func downloadFolderLabel(directory string) string {
	name := filepath.Base(directory)
	if name == "." || name == string(filepath.Separator) {
		return directory
	}
	return name
}

// prepareDownloadDirectory makes directory ready to receive files: it is
// created when missing, and must be a folder afterwards. The settings picker
// only offers folders that exist, but one can be deleted after it was chosen.
func prepareDownloadDirectory(directory string) error {
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	info, err := os.Stat(directory)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return os.ErrInvalid
	}
	return nil
}

// folderTarget writes received files into one folder. By default, a name
// collision creates a numbered copy.
type folderTarget struct {
	dir       string
	overwrite bool
	committed string // last file published by an overwrite-mode receive
	// exact, when set, is the one name the file is written under, replacing a
	// file of that name: the user chose it in a save dialog.
	exact   string
	current *os.File
	partial string
	info    zmodem.FileInfo
}

func (target *folderTarget) Open(info zmodem.FileInfo) (io.WriteCloser, error) {
	if target.overwrite {
		return target.stageSZFile(info)
	}
	target.finish()
	if target.exact != "" {
		path := filepath.Join(target.dir, target.exact)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			return nil, err
		}
		target.current, target.partial, target.info = file, path, info
		return &targetFile{target: target, File: file}, nil
	}
	for attempt := 0; attempt < 1000; attempt++ {
		name := info.Name
		if attempt > 0 {
			ext := filepath.Ext(name)
			name = name[:len(name)-len(ext)] + " (" + strconv.Itoa(attempt) + ")" + ext
		}
		path := filepath.Join(target.dir, name)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		target.current, target.partial, target.info = file, path, info
		return &targetFile{target: target, File: file}, nil
	}
	return nil, errors.New("too many files with that name")
}

// targetFile counts what it was given, so closing it can tell a finished file
// from one a cancelled transfer left short.
type targetFile struct {
	*os.File
	target  *folderTarget
	written int64
}

func (file *targetFile) Write(p []byte) (int, error) {
	n, err := file.File.Write(p)
	file.written += int64(n)
	return n, err
}

func (file *targetFile) Close() error {
	err := file.File.Close()
	if size := file.target.info.Size; err == nil && (size < 0 || file.written >= size) {
		if !file.target.info.ModTime.IsZero() {
			_ = os.Chtimes(file.target.partial, file.target.info.ModTime, file.target.info.ModTime)
		}
		file.target.partial = "" // complete: it stays
	}
	return err
}

// finish forgets a file that was completed.
func (target *folderTarget) finish() { target.partial = "" }

// discard removes the file that was being written when the transfer failed.
func (target *folderTarget) discard() {
	if target.current != nil {
		target.current.Close()
		if target.exact != "" {
			// A file whose size was never announced cannot tell a short copy from a
			// whole one: after a failure it is removed.
			os.Remove(filepath.Join(target.dir, target.exact))
		}
	}
	if target.partial != "" {
		os.Remove(target.partial)
		target.partial = ""
	}
}

func (target *folderTarget) close() {
	if target.current != nil {
		target.current.Close()
		target.current = nil
	}
}

// declareFileTransferDialog declares the offer. A running transfer is the corner
// card, so this dialog only asks where the files go or which files to send.
func (state *State) declareFileTransferDialog() {
	session, ok := state.sessionByIDPointer(state.modalSession)
	if !ok || session.transfer.phase != transferOffered {
		return
	}
	transfer, m, pal := &session.transfer, state.messages.Tools, state.pal
	address := session.Address
	title, description := m.TransferReceiveTitle, fmt.Sprintf(m.TransferReceiveOfferFmt, address)
	if transfer.sending {
		title, description = m.TransferSendTitle, fmt.Sprintf(m.TransferSendOfferFmt, address)
	}
	// The offer has room for an error line under the question.
	bodyHeight := withError(0, transfer.dialogError)
	canvas := ui.Canvas()
	viewport := dialogViewport()
	height := dialogContentHeight(canvas, *ui.PageTheme(), viewport, 540, description, bodyHeight)
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description, Width: 540, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitTransferDismiss, CloseID: hitTransferClose, InitialFocusID: hitTransferDecline,
	})
	dialog.Body(func() {
		if transfer.dialogError == "" {
			return
		}
		ui.Column().Fill().Children(func() {
			ui.TextSelectionArea(&transfer.dialogErrorSelection).Children(func() {
				ui.Text(transfer.dialogError).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.danger).LineHeight(20).MarginSides(8, 0, 0, 0)
			})
		})
	})
	saveFolder := state.downloadFolder()
	decline := components.ButtonAction{ID: hitTransferDecline, Label: m.TransferDecline, Variant: components.ButtonSecondary}
	dialog.Footer(func() {
		switch {
		case transfer.sending:
			label := m.TransferChooseFiles
			if transfer.protocol == transferTrzsz && transfer.trigger.Directory() {
				label = m.TransferChooseFolder
			}
			state.dialogActionFooter(decline, components.ButtonAction{ID: hitTransferChoose, Label: label})
		case saveFolder != "":
			state.dialogActionFooter(decline,
				components.ButtonAction{ID: hitTransferChoose, Label: m.TransferChooseFolder, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitTransferDownloads, Label: fmt.Sprintf(m.TransferToFolderFmt, elideMiddleRunes(downloadFolderLabel(saveFolder), 24))})
		default:
			state.dialogActionFooter(decline, components.ButtonAction{ID: hitTransferChoose, Label: m.TransferChooseFolder})
		}
	})
}

// declareTransferProgressCards declares the running transfers' floating cards
// in the page. Each sits in a corner and does not take the window: clicking
// elsewhere leaves the transfer going, and only its cancel button stops it.
// A remote desktop saving the files its user copied is such a transfer too.
func (state *State) declareTransferProgressCards() {
	running := 0
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.transfer.phase == transferRunning || session.desk.transferringFiles() || session.desk.pendingRemoteFiles() {
			running++
		}
	}
	if running == 0 {
		return
	}
	for index := range state.sessions {
		state.publishTransferProgress(&state.sessions[index])
	}
	// Bytes move on the transfer's own goroutine. Refresh the sampled
	// transfer rate even on quiet stretches when no bytes trigger a repaint.
	ui.Canvas().RequestFrameIn(time.Second)
	slot := 0
	for index := range state.sessions {
		session := &state.sessions[index]
		switch {
		case session.transfer.phase == transferRunning:
			state.declareOneTransferCard(session, slot)
		case session.desk.transferringFiles():
			state.declareDesktopFileCard(session, slot)
		case session.desk.pendingRemoteFiles():
			state.declareDesktopPendingCard(session, slot)
		default:
			continue
		}
		slot++
	}
}

func (state *State) declareOneTransferCard(session *Session, slot int) {
	transfer := &session.transfer
	m := state.messages.Tools
	title := m.TransferReceiveTitle
	if transfer.sending {
		title = m.TransferSendTitle
	}
	progress := transfer.progress
	rate := ""
	if bytesPerSecond, ok := transfer.rate.sample(state.now(), progress); ok {
		rate = fmt.Sprintf(m.TransferSpeedFmt, formatBytes(bytesPerSecond))
	}
	state.declareProgressCard(slot, progressCard{
		title: title, address: session.Address, name: progress.Name,
		line: transfer.text.format(progress.Done, progress.Size), rate: rate, fraction: progressFraction(progress.Done, progress.Size),
		cancel: hitTransferCancelFor.At(int(session.ID)),
	})
}

// progressCard is what one transfer's floating card shows.
type progressCard struct {
	title, address, name, line, rate string
	fraction                         float32
	cancel                           gfx.ID
	// accept, when set, makes the card a question rather than a progress report:
	// it shows no bar, and acceptLabel names the button that answers it.
	accept      gfx.ID
	acceptLabel string
}

// progressFraction is how much of size done is, zero while size is not known.
func progressFraction(done, size int64) float32 {
	if size <= 0 {
		return 0
	}
	return float32(float64(done) / float64(size))
}

// format returns the card's byte line for done out of size (-1: not known),
// made again only when they change.
func (text *transferText) format(done, size int64) string {
	if text.line == "" || text.done != done || text.size != size {
		text.done, text.size = done, size
		if size >= 0 {
			text.line = formatBytes(done) + " / " + formatBytes(size)
		} else {
			text.line = formatBytes(done)
		}
	}
	return text.line
}

// declareProgressCard declares one floating card, slot cards up from the
// window's bottom right corner.
func (state *State) declareProgressCard(slot int, spec progressCard) {
	viewport := state.windowRect()
	const (
		cardWidth  = float32(360)
		cardHeight = float32(148)
		margin     = float32(16)
		cardGap    = float32(8)
	)
	width := min(cardWidth, viewport.Width-2*margin)
	if width < 200 || viewport.Height < cardHeight+margin {
		return
	}
	card := gfx.Rect{
		X:      viewport.X + viewport.Width - width - margin,
		Y:      viewport.Y + viewport.Height - margin - float32(slot+1)*cardHeight - float32(slot)*cardGap,
		Width:  width,
		Height: cardHeight,
	}
	if minY := viewport.Y + windowBarHeight + 8; card.Y < minY {
		card.Y = minY
	}
	pal := state.pal
	name := spec.name
	if name == "" {
		name = "…"
	}
	const pad, gap = float32(12), float32(6)
	cancel := state.messages.Cancel
	ui.Overlay(ui.OverlaySpec{Band: ui.Band(transferProgressLayer), Bounds: card}).
		Pad(pad).Gap(gap).Radius(radius.popup).Border(1, pal.line).Background(pal.surface).Shadow(gfx.ShadowMD).
		HitWith(hitTransferProgress, "", gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true, SkipTab: true}).
		Children(func() {
			ui.Text(spec.title).Height(20).LineHeight(20).FillWidth().Ellipsis().
				FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(pal.text)
			if spec.address != "" {
				ui.Text(spec.address).Height(18).LineHeight(18).FillWidth().Ellipsis().
					FontSize(metrics.FontSizeS).Color(pal.muted)
			}
			ui.Text(name).Height(20).LineHeight(20).FillWidth().Ellipsis().
				FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(pal.text)
			if spec.acceptLabel == "" {
				ui.Progress(spec.fraction).Height(8).FillWidth().Label(spec.title + " " + name)
			}
			ui.Row().Height(28).FillWidth().Gap(8).Items(ui.Center).Children(func() {
				ui.Text(spec.line).Grow(1).Ellipsis().
					FontSize(metrics.FontSizeS).Color(pal.muted)
				if spec.rate != "" {
					ui.Text(spec.rate).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0)
				}
				ui.Button(cancel).Small().Secondary().Hit(spec.cancel, cancel)
				if spec.acceptLabel != "" {
					ui.Button(spec.acceptLabel).Small().Hit(spec.accept, spec.acceptLabel)
				}
			})
		})
}

// transferTrace is what the session's newest ZMODEM transfer sent and heard: the
// running one while it runs, else the one that ended last. It is empty for a
// tab that has not transferred, and for TRZSZ, which keeps no frame trace.
func (session *Session) transferTrace() []string {
	if tracer, ok := session.transfer.engine.(zmodem.Tracer); ok && session.transfer.phase != transferNone {
		return tracer.Trace()
	}
	return session.lastTransferTrace
}
