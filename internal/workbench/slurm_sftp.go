package workbench

import (
	"context"
	"fmt"
	"path"
	"strings"

	"motty/internal/slurm"
	"motty/internal/sshconn"
)

func slurmScript(session *Session, v *sftpView) string {
	if session == nil || v == nil || v.local || v.container || v.approximate || !session.hasServer() || session.interactiveOnlySession() || deviceConsoleSession(session) || (!session.host.System.IsLinux() && session.host.System != sshconn.SystemUnknown) || !path.IsAbs(v.path) || hasASCIIControlByte(v.path) {
		return ""
	}
	count, e := selectedSFTP(v)
	if count != 1 || !e.Mode.IsRegular() || e.IsLink() || !validRemoteBaseName(e.Name) || hasASCIIControlByte(e.Name) {
		return ""
	}
	switch strings.ToLower(path.Ext(e.Name)) {
	case ".sh", ".bash", ".sbatch", ".slurm":
		return path.Join(v.path, e.Name)
	}
	return ""
}

// Capture the exact file and transport the confirmation describes. Neither
// the active terminal nor the selected side of a file window is a target.
func (s *State) askSlurmSFTP(session *Session, v *sftpView) {
	p := slurmScript(session, v)
	if p == "" || v.busy || v.slurmSending || v.dialog != sftpDialogNone {
		return
	}
	conn := v.fileConnection(session)
	if conn == nil {
		return
	}
	s.openSFTPDialog(v, sftpDialogSlurm)
	if v.dialog == sftpDialogSlurm {
		v.slurmPath = p
		v.slurmConn = conn
	}
}

func (s *State) submitSlurmSFTP(v *sftpView) {
	p, conn := v.slurmPath, v.slurmConn
	s.closeSFTPDialog(v)
	session, ok := s.sftpSession(v)
	if !ok || v.busy || v.slurmSending || conn == nil || conn != v.fileConnection(session) || p == "" || p != slurmScript(session, v) {
		v.errorText = s.messages.History.StatusNotConnected
		return
	}
	v.slurmSending = true
	v.errorText = ""
	v.status = sftpStatus{text: s.messages.Tools.RemoteLoading}
	ctx, cancel := context.WithTimeout(context.Background(), remoteTimeout)
	go func() {
		defer cancel()
		id, err := slurm.Submit(ctx, conn, p)
		s.aiPost(func(owner *State) {
			v.slurmSending = false
			if _, ok := owner.sftpSession(v); !ok {
				return
			}
			v.status = sftpStatus{}
			if err != nil {
				v.errorText = owner.slurmText().Unknown
			} else {
				v.status = sftpStatus{text: fmt.Sprintf(owner.slurmText().Submitted, id)}
			}
			if v.detached != nil {
				v.detached.invalidate()
			}
		})
	}()
}
