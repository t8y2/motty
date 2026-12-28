package workbench

import (
	"motty/internal/i18n"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

// Overrides live on a single dial, not on the catalog host or its copies.
type sshRetry struct {
	key, password string
	save, used    bool
	original      Host
}

func (state *State) offerSSHRetry(s *Session) {
	id, conn, host := s.ID, s.conn, s.host
	s.retryPrompt = false
	s.retryLogin = nil
	choices := []string{}
	keys := map[string]string{}
	_ = state.tryLoadVaultIdentities()
	for _, k := range state.identities {
		if k.Fingerprint != "" && k.Error == "" {
			label := k.Name + " · " + k.Fingerprint
			choices = append(choices, label)
			keys[label] = k.Fingerprint
		}
	}
	keyLabel, saveLabel, invalid := "Private key / certificate", "Replace saved login after success", "Enter a password or choose one key."
	if state.language == i18n.Chinese || state.language == i18n.TraditionalChinese {
		keyLabel, saveLabel, invalid = "私钥 / 证书", "登录成功后覆盖原登录设置", "请输入密码或选择一把密钥，二选一。"
	}
	state.openForm(formDialog{title: state.messages.PasswordRetry, description: passwordDialogAddress(state, s), submit: state.messages.Connect, checkLabel: saveLabel,
		cancel: func(st *State) {
			if cur, ok := st.sessionByIDPointer(id); ok && cur.conn == conn && cur.phase == sshconn.PhasePasswordPrompt {
				cur.answered = promptKey(cur.phase, cur.prompt)
				cur.conn.Cancel()
			}
		},
		run: func(st *State, f *formDialog) string {
			cur, ok := st.sessionByIDPointer(id)
			if !ok || cur.conn != conn || !sameEndpoint(cur.host, host) {
				return st.messages.HostSaveMissing
			}
			pw, key := f.value(0), keys[f.value(1)]
			if (pw == "") == (key == "") || f.value(1) != "" && key == "" {
				return invalid
			}
			if f.checked {
				if host.CatalogID == "" {
					return st.messages.HostSaveMissing
				}
				if st.secrets.vault == nil || st.secrets.vault.PrepareIfUnlocked() != nil {
					return st.messages.VaultUnavailable
				}
			}
			cur.retryLogin = &sshRetry{password: pw, key: key, save: f.checked, original: host}
			cur.avoidShare = true
			st.startConnection(cur, host)
			return ""
		}}, formField{label: state.messages.FieldPassword, secure: true}, formField{label: keyLabel, choices: choices})
}

func (state *State) finishSSHRetry(s *Session) {
	r := s.retryLogin
	s.retryLogin = nil
	if r == nil || !r.save || r.password != "" && !r.used {
		return
	}
	h, ok := state.hostByID(s.HostID)
	if !ok || h.CatalogID != r.original.CatalogID || !sameEndpoint(h, r.original) || h.Auth != r.original.Auth || h.Identity != r.original.Identity || h.Credential != r.original.Credential {
		state.status = state.messages.HostSaveMissing
		return
	}
	next := h
	next.Credential = ""
	next.Identity = r.key
	next.Auth = authPassword
	if r.key != "" {
		next.Auth = authPrivateKey
		next.AppendTOTP = false
	}
	if state.secrets.vault == nil {
		state.status = state.messages.VaultUnavailable
		return
	}
	change := vault.Change{Name: hostSecretName(h.CatalogID, hostPasswordPart), Value: r.password, Delete: r.password == ""}
	if err := state.secrets.vault.ApplyWithCommit([]vault.Change{change}, func() error { return state.saveEditedHost(next, h, false) }); err != nil {
		state.status = state.hostPasswordSaveError(err)
	}
}
