package workbench

import (
	"errors"
	"strings"

	"motty/internal/cloudsync"
	"motty/internal/gist"
	"motty/internal/i18n"
	"motty/internal/repofile"
	"motty/internal/s3"
	"motty/internal/syncrelay"
	"motty/internal/webdav"
)

// The places the encrypted backup can be kept. Each is a
// cloudsync.Store; this file holds what is particular to the settings of S3,
// Gist and a repository on a self-hosted git service, and the forms that ask for
// them. WebDAV, the first one, is in backup_ui.go.

type syncKind int8

const (
	syncWebDAV syncKind = iota
	syncS3
	syncGist
	syncRepofile
	syncSFTP
)

// The names of the kinds in the state file; WebDAV has none, as it came first.
const (
	savedKindS3       = "s3"
	savedKindGist     = "gist"
	savedKindRepofile = "repofile"
	savedKindSFTP     = "sftp"
)

const (
	s3SecretName      = "s3:secret"
	gistTokenSecret   = "gist:token"
	giteeTokenSecret  = "gitee:token"
	giteaTokenSecret  = "gitea:token"
	gitlabTokenSecret = "gitlab:token"
	cnbTokenSecret    = "cnb:token"
)

// savedAuthGitHubCLI is how the state file says the GitHub token is read from
// the GitHub CLI; an empty one is a token in the saved passwords, which came
// first.
const savedAuthGitHubCLI = "gh"

// savedProviderGitee is how the state file names the Gitee snippet service;
// an empty provider is GitHub, which came first.
const savedProviderGitee = "gitee"

// savedProviderGitLab is how the state file names GitLab; an empty provider is
// Gitea, which came first.
const savedProviderGitLab = "gitlab"

// savedProviderCNB is how the state file names CNB.
const savedProviderCNB = "cnb"

// s3Settings is the bucket and the key's public half. The secret half is in the
// vault.
type s3Settings struct {
	endpoint, region, bucket, key, accessKey string
	pathStyle                                bool
}

// savedS3 is s3Settings in the state file.
type savedS3 struct {
	Endpoint  string `json:"endpoint"`
	Region    string `json:"region,omitempty"`
	Bucket    string `json:"bucket"`
	Key       string `json:"key,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	PathStyle bool   `json:"path_style,omitempty"`
}

// gistSettings is where the backup is on a snippet service. The token is in the
// vault, unless cli is set: then there is none, and every sync asks the GitHub
// CLI for the one it holds.
type gistSettings struct {
	provider      gist.Provider
	id, file, api string
	cli           bool
}

// savedGist is gistSettings in the state file.
type savedGist struct {
	Provider string `json:"provider,omitempty"`
	ID       string `json:"id,omitempty"`
	File     string `json:"file,omitempty"`
	API      string `json:"api,omitempty"`
	Auth     string `json:"auth,omitempty"`
}

func (saved *savedS3) settings() s3Settings {
	return s3Settings{endpoint: saved.Endpoint, region: saved.Region, bucket: saved.Bucket, key: saved.Key,
		accessKey: saved.AccessKey, pathStyle: saved.PathStyle}
}

func (settings s3Settings) saved() *savedS3 {
	return &savedS3{Endpoint: settings.endpoint, Region: settings.region, Bucket: settings.bucket, Key: settings.key,
		AccessKey: settings.accessKey, PathStyle: settings.pathStyle}
}

func (saved *savedGist) settings() gistSettings {
	provider := gist.GitHub
	if saved.Provider == savedProviderGitee {
		provider = gist.Gitee
	}
	return gistSettings{provider: provider, id: saved.ID, file: saved.File, api: saved.API,
		cli: provider == gist.GitHub && saved.Auth == savedAuthGitHubCLI}
}

func (settings gistSettings) saved() *savedGist {
	saved := &savedGist{ID: settings.id, File: settings.file, API: settings.api}
	if settings.provider == gist.Gitee {
		saved.Provider = savedProviderGitee
	}
	if settings.cli {
		saved.Auth = savedAuthGitHubCLI
	}
	return saved
}

// tokenSecretName is the vault entry of the access token; the GitHub CLI login
// has none.
func (settings gistSettings) tokenSecretName() string {
	if settings.cli {
		return ""
	}
	if settings.provider == gist.Gitee {
		return giteeTokenSecret
	}
	return gistTokenSecret
}

// repofileSettings is where the backup is in a repository on a git service,
// on its default branch. The token is in the vault.
type repofileSettings struct {
	provider           repofile.Provider
	server, repository string
	path               string
}

// savedRepofile is repofileSettings in the state file.
type savedRepofile struct {
	Provider   string `json:"provider,omitempty"`
	Server     string `json:"server,omitempty"`
	Repository string `json:"repository"`
	Path       string `json:"path,omitempty"`
}

func (saved *savedRepofile) settings() repofileSettings {
	provider := repofile.Gitea
	switch saved.Provider {
	case savedProviderGitLab:
		provider = repofile.GitLab
	case savedProviderCNB:
		provider = repofile.CNB
	}
	return repofileSettings{provider: provider, server: saved.Server, repository: saved.Repository, path: saved.Path}
}

func (settings repofileSettings) saved() *savedRepofile {
	saved := &savedRepofile{Server: settings.server, Repository: settings.repository, Path: settings.path}
	switch settings.provider {
	case repofile.GitLab:
		saved.Provider = savedProviderGitLab
	case repofile.CNB:
		saved.Provider = savedProviderCNB
	}
	return saved
}

// tokenSecretName is the vault entry of the service's access token.
func (settings repofileSettings) tokenSecretName() string {
	switch settings.provider {
	case repofile.GitLab:
		return gitlabTokenSecret
	case repofile.CNB:
		return cnbTokenSecret
	}
	return giteaTokenSecret
}

// gistHolder is a store that may have made a gist during an upload.
type gistHolder interface{ ID() string }

// configured says whether a service is set.
func (view *syncState) configured() bool {
	switch view.kind {
	case syncS3:
		return view.s3.endpoint != "" && view.s3.bucket != ""
	case syncGist:
		return true
	case syncRepofile:
		return view.repofile.repository != ""
	case syncSFTP:
		return view.sftp.hostID != ""
	}
	return view.url != ""
}

// secretName is the vault entry that holds the service's password, key or
// token; empty when the service needs none (the GitHub CLI login or SFTP, which
// uses the selected SSH host's own credentials).
func (view syncState) secretName() string {
	return view.targetSecretName(view.serviceSecretName())
}

func (view syncState) serviceSecretName() string {
	switch view.kind {
	case syncS3:
		return s3SecretName
	case syncGist:
		return view.gist.tokenSecretName()
	case syncRepofile:
		return view.repofile.tokenSecretName()
	case syncSFTP:
		return ""
	}
	return webdavPasswordSecret
}

// location describes where the backup is kept, for the settings page.
func (view *syncState) location() string {
	switch view.kind {
	case syncS3:
		return strings.TrimSuffix(view.s3.endpoint, "/") + "/" + view.s3.bucket + "/" + strings.TrimPrefix(view.s3.key, "/")
	case syncGist:
		file := view.gist.file
		if file == "" {
			file = gist.DefaultFile
		}
		name := "GitHub Gist"
		if view.gist.provider == gist.Gitee {
			name = "Gitee"
		} else if view.gist.cli {
			name = "GitHub Gist (gh)"
		}
		if view.gist.api != "" {
			name += " " + view.gist.api
		}
		if view.gist.id != "" {
			name += " " + view.gist.id
		}
		return name + " (" + file + ")"
	case syncRepofile:
		path := view.repofile.path
		if path == "" {
			path = repofile.DefaultPath
		}
		server := view.repofile.server
		if server == "" {
			server = repofile.DefaultServerFor(view.repofile.provider)
		}
		return view.repofile.provider.String() + " " + strings.TrimSuffix(server, "/") + "/" + view.repofile.repository + "/" + path
	case syncSFTP:
		return "SFTP " + view.sftp.hostID + " (" + view.sftp.effectivePath() + ")"
	}
	location := strings.TrimSuffix(view.url, "/") + "/" + strings.TrimPrefix(view.path, "/")
	if view.user != "" {
		location += " (" + view.user + ")"
	}
	return location
}

// fieldsError is what to say when the service's secret or the backup password
// is not in the vault.
func (view *syncState) fieldsError(m i18n.ToolsMessages) string {
	switch view.kind {
	case syncS3:
		return m.S3ErrFields
	case syncGist:
		if view.gist.cli {
			return m.GistErrBackupPassword
		}
		return m.GistErrFields
	case syncRepofile:
		return m.RepofileErrFields
	case syncSFTP:
		return m.GistErrBackupPassword
	}
	return m.SyncErrFields
}

// newStore builds the client for the service with its secret.
func (view *syncState) newStore(secret string) (cloudsync.Store, error) {
	switch view.kind {
	case syncS3:
		config := view.s3.config(secret)
		config.AllowInsecureHTTP = view.allowInsecureHTTP
		return openSyncStore(syncrelay.Config{S3: &config})
	case syncGist:
		return openSyncStore(syncrelay.Config{Gist: &gist.Config{Provider: view.gist.provider, Token: secret, GitHubCLI: view.gist.cli, ID: view.gist.id, File: view.gist.file, APIBase: view.gist.api}})
	case syncRepofile:
		settings := view.repofile
		return openSyncStore(syncrelay.Config{Repo: &repofile.Config{Provider: settings.provider, Server: settings.server, Token: secret,
			Repository: settings.repository, Path: settings.path, AllowInsecureHTTP: view.allowInsecureHTTP}})
	}
	return openSyncStore(syncrelay.Config{DAV: &webdav.Config{URL: view.url, User: view.user, Password: secret, Path: view.path, AllowInsecureHTTP: view.allowInsecureHTTP}})
}

func (settings s3Settings) config(secret string) s3.Config {
	return s3.Config{Endpoint: settings.endpoint, Region: settings.region, Bucket: settings.bucket, Key: settings.key,
		AccessKey: settings.accessKey, Secret: secret, PathStyle: settings.pathStyle}
}

// hasSyncSecret says whether the vault already holds the entry.
func (state *State) hasSyncSecret(name string) bool {
	if state.secrets.vault == nil {
		return false
	}
	_, found, err := state.secrets.vault.Get(name)
	return err == nil && found
}

// --- S3 ------------------------------------------------------------------

type s3Setup struct {
	current                           syncState
	settings                          s3Settings
	allowInsecureHTTP                 bool
	accessKey, secret, backupPassword string
}

func (state *State) openS3Configure(target syncState) {
	current := target.s3
	if !target.configured() {
		current = s3Settings{pathStyle: true}
	}
	state.openS3Bucket(&s3Setup{
		current: target, settings: current, accessKey: current.accessKey,
		allowInsecureHTTP: target.allowInsecureHTTP,
	})
}

func (state *State) openS3Bucket(draft *s3Setup) {
	m := state.messages.Tools
	current := draft.settings
	form := state.openForm(formDialog{
		title: m.S3DialogTitle, description: m.S3DialogDescription, submit: m.S3Next,
		run:        func(state *State, form *formDialog) string { return state.runS3Bucket(form, draft) },
		checkLabel: m.SyncAllowInsecureHTTP, checkDescription: m.SyncInsecureHTTPDescription,
		checked: draft.allowInsecureHTTP,
	},
		formField{label: m.S3Endpoint, placeholder: "https://s3.eu-west-1.amazonaws.com"},
		formField{label: m.S3Region, placeholder: "us-east-1"},
		formField{label: m.S3Bucket},
		formField{label: m.S3Key, placeholder: s3.DefaultKey},
		formField{label: m.S3PathStyle, placeholder: "yes"},
	)
	form.set(0, current.endpoint)
	form.set(1, current.region)
	form.set(2, current.bucket)
	form.set(3, current.key)
	if current.endpoint != "" {
		form.set(4, map[bool]string{true: "yes", false: "no"}[current.pathStyle])
	}
}

func (state *State) runS3Bucket(form *formDialog, draft *s3Setup) string {
	m := state.messages.Tools
	endpoint := strings.TrimSpace(form.value(0))
	if endpoint == "" {
		return m.S3ErrFields
	}
	settings := s3Settings{
		endpoint: endpoint, region: strings.TrimSpace(form.value(1)), bucket: strings.TrimSpace(form.value(2)),
		key: strings.TrimSpace(form.value(3)), accessKey: draft.accessKey,
	}
	if settings.key == "" {
		settings.key = s3.DefaultKey
	}
	switch strings.ToLower(strings.TrimSpace(form.value(4))) {
	case "", "yes", "y", "true", "1":
		settings.pathStyle = true
	case "no", "n", "false", "0":
	default:
		return m.S3ErrFields
	}
	if settings.bucket == "" {
		return m.S3ErrFields
	}
	check := settings.config("x")
	check.AccessKey = "x"
	check.AllowInsecureHTTP = form.checked
	if _, err := s3.New(check, nil); err != nil {
		if errors.Is(err, cloudsync.ErrInsecure) {
			return m.SyncErrInsecure
		}
		return m.SyncErrAddress
	}
	// The second form opens once this one has closed, in a frame of its own, so
	// that its first field takes the focus like any newly opened dialog.
	draft.settings, draft.allowInsecureHTTP = settings, form.checked
	state.aiPost(func(state *State) { state.openS3Login(draft) })
	return ""
}

func (state *State) openS3Login(draft *s3Setup) {
	m := state.messages.Tools
	form := state.openForm(formDialog{
		title: m.S3LoginTitle, description: m.S3LoginDescription, submit: m.SyncSave,
		run: func(state *State, form *formDialog) string {
			return state.runS3Login(draft.current, form, draft.settings, draft.allowInsecureHTTP)
		},
		backLabel: m.S3Back,
		back: func(state *State, form *formDialog) {
			draft.accessKey, draft.secret, draft.backupPassword = form.value(0), form.value(1), form.value(2)
			state.aiPost(func(state *State) { state.openS3Bucket(draft) })
		},
	},
		formField{label: m.S3AccessKey},
		formField{label: m.S3Secret, secure: true},
		formField{label: m.BackupPassword, placeholder: m.BackupPasswordPlaceholder, secure: true},
	)
	form.set(0, draft.accessKey)
	form.set(1, draft.secret)
	form.set(2, draft.backupPassword)
	state.markSavedSyncSecrets(form, draft.current, 1, 2)
}

func (state *State) runS3Login(current syncState, form *formDialog, settings s3Settings, allowInsecureHTTP bool) string {
	settings.accessKey = strings.TrimSpace(form.value(0))
	if settings.accessKey == "" {
		return state.messages.Tools.S3ErrFields
	}
	next := syncState{kind: syncS3, s3: settings, allowInsecureHTTP: allowInsecureHTTP}
	return state.saveSyncTarget(current, next, form.value(1), form.value(2))
}

// --- Gist and Gitee ------------------------------------------------------

func (state *State) openSnippetConfigure(provider gist.Provider, current syncState) {
	m := state.messages.Tools
	title, description := m.GistDialogTitle, m.GistDialogDescription
	idLabel := m.GistID
	if provider == gist.Gitee {
		title, description, idLabel = m.GiteeDialogTitle, m.GiteeDialogDescription, m.GiteeID
	}
	fields := []formField{
		{label: m.GistToken, secure: true},
		{label: idLabel},
		{label: m.GistFile, placeholder: gist.DefaultFile},
		{label: m.GistAPI, placeholder: gist.DefaultAPIBaseFor(provider)},
	}
	if provider == gist.GitHub {
		if browserPlatform() {
			description = m.GistWebDialogDescription
		} else {
			fields[0].placeholder = m.GistTokenPlaceholder
		}
	}
	fields = append(fields, formField{label: m.BackupPassword, placeholder: m.BackupPasswordPlaceholder, secure: true})
	form := state.openForm(formDialog{
		title: title, description: description, submit: m.SyncSave,
		run: func(state *State, form *formDialog) string { return state.runSnippetConfigure(provider, current, form) },
	}, fields...)
	form.set(1, current.gist.id)
	form.set(2, current.gist.file)
	form.set(3, current.gist.api)
	state.markSavedSyncSecrets(form, current, 0, 4)
}

func (state *State) runSnippetConfigure(provider gist.Provider, current syncState, form *formDialog) string {
	m := state.messages.Tools
	settings := gistSettings{provider: provider, id: strings.TrimSpace(form.value(1)), file: strings.TrimSpace(form.value(2)), api: strings.TrimSpace(form.value(3))}
	token, backupPassword := strings.TrimSpace(form.value(0)), form.value(4)
	if settings.file == gist.DefaultFile {
		settings.file = ""
	}
	if settings.api == gist.DefaultAPIBaseFor(provider) {
		settings.api = ""
	}
	// An existing token login keeps its authentication method when left blank.
	// A new native GitHub target can instead use the local GitHub CLI.
	settings.cli = !browserPlatform() && provider == gist.GitHub && token == "" &&
		(!current.configured() || current.gist.cli)
	check := gist.Config{Provider: provider, Token: "x", ID: settings.id, File: settings.file, APIBase: settings.api}
	if settings.cli {
		check.Token, check.GitHubCLI = "", true
	}
	if _, err := gist.New(check, nil); err != nil {
		if errors.Is(err, cloudsync.ErrInsecure) {
			return m.SyncErrInsecure
		}
		return m.SyncErrAddress
	}
	return state.saveSyncTarget(current, syncState{kind: syncGist, gist: settings}, token, backupPassword)
}

// --- Gitea, GitLab and CNB -----------------------------------------------------

func (state *State) openRepositoryConfigure(provider repofile.Provider, current syncState) {
	m := state.messages.Tools
	title, description := m.GiteaDialogTitle, m.GiteaDialogDescription
	switch provider {
	case repofile.GitLab:
		title, description = m.GitLabDialogTitle, m.GitLabDialogDescription
	case repofile.CNB:
		title, description = m.CNBDialogTitle, m.CNBDialogDescription
	}
	form := state.openForm(formDialog{
		title: title, description: description, submit: m.SyncSave,
		run: func(state *State, form *formDialog) string {
			return state.runRepositoryConfigure(provider, current, form)
		},
		checkLabel: m.SyncAllowInsecureHTTP, checkDescription: m.SyncInsecureHTTPDescription,
		checked: current.allowInsecureHTTP,
	},
		formField{label: m.GistToken, secure: true},
		formField{label: m.RepofileServer, placeholder: repofile.DefaultServerFor(provider)},
		formField{label: m.RepofileRepository, placeholder: "alice/motty-backup"},
		formField{label: m.RepofileFile, placeholder: repofile.DefaultPath, path: true},
		formField{label: m.BackupPassword, placeholder: m.BackupPasswordPlaceholder, secure: true},
	)
	form.set(1, current.repofile.server)
	form.set(2, current.repofile.repository)
	form.set(3, current.repofile.path)
	state.markSavedSyncSecrets(form, current, 0, 4)
}

func (state *State) runRepositoryConfigure(provider repofile.Provider, current syncState, form *formDialog) string {
	m := state.messages.Tools
	repository := strings.TrimSpace(form.value(2))
	if repository == "" {
		return m.RepofileErrFields
	}
	settings := repofileSettings{provider: provider, server: strings.TrimSpace(form.value(1)), repository: repository,
		path: strings.Trim(strings.TrimSpace(form.value(3)), "/")}
	if settings.server == repofile.DefaultServerFor(provider) {
		settings.server = ""
	}
	if settings.path == repofile.DefaultPath {
		settings.path = ""
	}
	token, backupPassword := strings.TrimSpace(form.value(0)), form.value(4)
	_, err := repofile.New(repofile.Config{Provider: provider, Server: settings.server, Token: "x", Repository: settings.repository,
		Path: settings.path, AllowInsecureHTTP: form.checked}, nil)
	if err != nil {
		switch {
		case errors.Is(err, cloudsync.ErrInsecure):
			return m.SyncErrInsecure
		case errors.Is(err, repofile.ErrNotServer):
			return m.SyncErrAddress
		case errors.Is(err, repofile.ErrNotRepository):
			return m.RepofileErrRepository
		}
		return m.RepofileErrFields
	}
	next := syncState{kind: syncRepofile, repofile: settings, allowInsecureHTTP: form.checked}
	return state.saveSyncTarget(current, next, token, backupPassword)
}
