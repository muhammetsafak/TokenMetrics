package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/muhammetsafak/TokenMetrics/internal/notify"
	"github.com/muhammetsafak/TokenMetrics/internal/update"
)

const (
	// SettingUpdate is the settings key of the update configuration (mode,
	// channel, skipped version, last check).
	SettingUpdate = "update"

	// UpdateCheckInterval is the period of the scheduled update check.
	UpdateCheckInterval = 24 * time.Hour
	// UpdateStartupDelay is how long after startup the first check runs.
	UpdateStartupDelay = 30 * time.Second
	// UpdateRetryDelay is the wait before a scheduled check that failed is
	// repeated.
	UpdateRetryDelay = time.Hour
	// updateCheckTimeout bounds one release lookup.
	updateCheckTimeout = time.Minute

	// ReleasePagePrefix is what OpenReleasePage accepts: pages of this
	// repository's releases, nothing else.
	ReleasePagePrefix = "https://github.com/muhammetsafak/TokenMetrics/releases/"

	maxVersionTagLen = 64
)

// UpdateClient is the part of *update.Client the service uses; tests replace
// it. The real client is *update.Client.
type UpdateClient interface {
	Check(ctx context.Context, current string, beta bool, skipped string) (update.Release, bool, error)
	Download(ctx context.Context, rel update.Release, goos, goarch, dir string) (*update.Downloaded, error)
}

// UpdateOps are the platform operations of an installation; tests replace
// them. A nil field selects the real function of the update package.
type UpdateOps struct {
	ResolveTarget func() (string, error)
	CanInstall    func(target string) update.InstallStatus
	Extract       func(archivePath, dest string, lim update.Limits) error
	Apply         func(srcDir, target string) error
	CleanupOld    func(target string) error
}

// UpdateConfig configures the updater of a Service. The zero value is usable:
// the version is then "dev" (no checks), the client and the operations are the
// real ones.
type UpdateConfig struct {
	// Version is the running release version ("dev" for a local build).
	Version string
	// Client defaults to a client for the GitHub releases of the project.
	Client UpdateClient
	Ops    UpdateOps
	// GOOS, GOARCH and TempDir default to the runtime's and os.TempDir.
	GOOS, GOARCH string
	TempDir      string
}

// Option adjusts the Config that Open builds.
type Option func(*Config)

// WithVersion sets the running release version (see UpdateConfig.Version).
func WithVersion(version string) Option {
	return func(c *Config) { c.Update.Version = version }
}

// updateStored is the value of the SettingUpdate settings key.
type updateStored struct {
	Mode           string `json:"mode"`
	Beta           bool   `json:"beta"`
	SkippedVersion string `json:"skipped_version"`
	LastCheck      string `json:"last_check"`
	// NotifiedVersion is the newest release the user was notified about, so
	// the notification is sent once per release.
	NotifiedVersion string `json:"notified_version,omitempty"`
}

func (st updateStored) lastCheckTime() time.Time {
	t, err := time.Parse(time.RFC3339, st.LastCheck)
	if err != nil {
		return time.Time{}
	}
	return t
}

// updater is the state machine behind the update bindings. All fields below
// mu are guarded by it.
type updater struct {
	s        *Service
	client   UpdateClient
	ops      UpdateOps
	version  string
	devBuild bool
	goos     string
	goarch   string
	tempDir  string

	// setMu serializes the read-modify-write cycles of the stored settings.
	setMu sync.Mutex
	// emitMu serializes the snapshot and the delivery of status events, so
	// they reach the observer in the order the states happened.
	emitMu sync.Mutex
	wg     sync.WaitGroup
	// wake tells the scheduler that the settings changed.
	wake chan struct{}

	mu             sync.Mutex
	state          string
	rel            *update.Release // the release of the available / installed state
	errText        string
	notInstallable string
	target         string // the installed target, for the restart
	lastCheck      time.Time
	lastFailed     bool // the last scheduled check failed
	busy           bool // a check or an install is running
	observer       func(UpdateStatusDTO)

	// notifier is read without a lock, so replacing it never waits. It is
	// the application's bounded notify.Dispatcher (see Background).
	notifier atomic.Pointer[notify.Notifier]
}

func newUpdater(s *Service, cfg UpdateConfig) *updater {
	u := &updater{
		s:       s,
		client:  cfg.Client,
		ops:     cfg.Ops,
		version: cfg.Version,
		goos:    cfg.GOOS,
		goarch:  cfg.GOARCH,
		tempDir: cfg.TempDir,
		wake:    make(chan struct{}, 1),
		state:   UpdateStateIdle,
	}
	if u.client == nil {
		u.client = update.New(update.Config{CurrentVersion: cfg.Version})
	}
	if u.ops.ResolveTarget == nil {
		u.ops.ResolveTarget = update.ResolveTarget
	}
	if u.ops.CanInstall == nil {
		u.ops.CanInstall = update.CanInstall
	}
	if u.ops.Extract == nil {
		u.ops.Extract = update.Extract
	}
	if u.ops.Apply == nil {
		u.ops.Apply = update.Apply
	}
	if u.ops.CleanupOld == nil {
		u.ops.CleanupOld = update.CleanupOld
	}
	if u.goos == "" {
		u.goos = runtime.GOOS
	}
	if u.goarch == "" {
		u.goarch = runtime.GOARCH
	}
	if u.tempDir == "" {
		u.tempDir = os.TempDir()
	}
	if _, err := update.ParseCurrent(cfg.Version); err != nil {
		u.devBuild = true
		u.state = UpdateStateDevBuild
	}
	return u
}

// ---- settings -------------------------------------------------------------

func validUpdateMode(mode string) bool {
	return mode == UpdateModeOff || mode == UpdateModeAsk || mode == UpdateModeAuto
}

// load reads the stored settings (the defaults when there are none) and
// refreshes the cached last check time.
func (u *updater) load(ctx context.Context) (updateStored, error) {
	var st updateStored
	found, err := u.s.st.GetSetting(ctx, SettingUpdate, &st)
	if err != nil {
		return updateStored{}, err
	}
	if !found || !validUpdateMode(st.Mode) {
		st.Mode = UpdateModeAsk
	}
	u.mu.Lock()
	u.lastCheck = st.lastCheckTime()
	u.mu.Unlock()
	return st, nil
}

// modify applies fn to the stored settings and saves the result.
func (u *updater) modify(ctx context.Context, fn func(*updateStored)) (updateStored, error) {
	u.setMu.Lock()
	defer u.setMu.Unlock()
	st, err := u.load(ctx)
	if err != nil {
		return updateStored{}, err
	}
	fn(&st)
	if err := u.s.st.SetSetting(ctx, SettingUpdate, st); err != nil {
		return updateStored{}, err
	}
	u.mu.Lock()
	u.lastCheck = st.lastCheckTime()
	u.mu.Unlock()
	return st, nil
}

func (st updateStored) dto() UpdateSettingsDTO {
	d := UpdateSettingsDTO{Mode: st.Mode, Beta: st.Beta, SkippedVersion: st.SkippedVersion}
	if t := st.lastCheckTime(); !t.IsZero() {
		d.LastCheckMs = t.UnixMilli()
	}
	return d
}

// validVersionTag accepts the empty string (no version) and a string that
// parses as a release tag.
func validVersionTag(tag string) bool {
	if tag == "" {
		return true
	}
	if len(tag) > maxVersionTagLen {
		return false
	}
	_, err := update.ParseVersion(tag)
	return err == nil
}

// ---- status ---------------------------------------------------------------

// status snapshots the state.
func (u *updater) status() UpdateStatusDTO {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.statusLocked()
}

func (u *updater) statusLocked() UpdateStatusDTO {
	d := UpdateStatusDTO{
		State:          u.state,
		CurrentVersion: u.version,
		NotInstallable: u.notInstallable,
		Error:          u.errText,
	}
	if u.rel != nil {
		d.LatestVersion = u.rel.Tag
		d.ReleaseURL = u.rel.URL
	}
	if !u.lastCheck.IsZero() {
		d.LastCheckMs = u.lastCheck.UnixMilli()
	}
	return d
}

// emit hands the current status to the observer.
func (u *updater) emit() {
	u.emitMu.Lock()
	defer u.emitMu.Unlock()
	u.mu.Lock()
	obs, d := u.observer, u.statusLocked()
	u.mu.Unlock()
	if obs != nil {
		obs(d)
	}
}

// ---- checks ---------------------------------------------------------------

// installability reports where an update would go and why it could not.
func (u *updater) installability() (target, reason string) {
	target, err := u.ops.ResolveTarget()
	if err != nil {
		return "", UpdateUnsupported
	}
	switch u.ops.CanInstall(target) {
	case update.InstallOK:
		return target, ""
	case update.InstallManaged:
		return target, UpdateManaged
	case update.InstallNotWritable:
		return target, UpdateNotWritable
	default:
		return target, UpdateUnsupported
	}
}

// checkOrigin says who started a check. The update mode governs the
// automatic ones only (user decision, PRD): "off" stops everything the
// application does on its own, a check the user asks for still runs.
type checkOrigin int

const (
	// checkScheduled is the timer's check (startup and every 24 hours). It
	// does nothing with the mode "off", honors the skipped version and
	// notifies once per release.
	checkScheduled checkOrigin = iota
	// checkRequested is the user's explicit "check now" (CheckForUpdates). It
	// runs in every mode, ignores the skipped version and sends no
	// notification: the user is looking at the answer.
	checkRequested
)

// check looks for a newer release for the given origin (see checkOrigin). The
// returned status carries a failure in State and Error; the error is for
// settings problems.
func (u *updater) check(ctx context.Context, origin checkOrigin) (UpdateStatusDTO, error) {
	manual := origin == checkRequested
	st, err := u.load(ctx)
	if err != nil {
		return u.status(), err
	}
	if !manual && st.Mode == UpdateModeOff {
		return u.status(), nil
	}

	u.mu.Lock()
	if u.devBuild || u.busy || u.state == UpdateStateInstalled {
		// A development build has nothing to compare, a running check or
		// download is not repeated, and an installed update waits for the
		// restart (the running version is still the old one).
		d := u.statusLocked()
		u.mu.Unlock()
		return d, nil
	}
	u.busy = true
	u.state = UpdateStateChecking
	u.errText = ""
	u.mu.Unlock()
	u.emit()

	skipped := st.SkippedVersion
	if manual {
		skipped = ""
	}
	cctx, cancel := context.WithTimeout(ctx, updateCheckTimeout)
	rel, found, cerr := u.client.Check(cctx, u.version, st.Beta, skipped)
	cancel()

	if cerr != nil {
		u.s.log.Warn("update check failed", "error", cerr)
		u.mu.Lock()
		u.busy = false
		u.state = UpdateStateError
		u.errText = updateErrorText(cerr)
		u.rel, u.notInstallable = nil, ""
		u.lastFailed = !manual
		d := u.statusLocked()
		u.mu.Unlock()
		u.emit()
		return d, nil
	}

	if _, err := u.modify(ctx, func(s *updateStored) { s.LastCheck = u.s.now().UTC().Format(time.RFC3339) }); err != nil {
		u.s.log.Warn("save update check time", "error", err)
	}

	if !found {
		u.mu.Lock()
		u.busy = false
		u.state = UpdateStateUpToDate
		u.rel, u.notInstallable, u.errText = nil, "", ""
		u.lastFailed = false
		d := u.statusLocked()
		u.mu.Unlock()
		u.emit()
		return d, nil
	}

	target, reason := u.installability()
	auto := st.Mode == UpdateModeAuto && reason == "" && rel.Tag != st.SkippedVersion
	u.mu.Lock()
	u.rel, u.notInstallable, u.errText = &rel, reason, ""
	u.lastFailed = false
	if auto {
		u.startInstallLocked(ctx, rel, target, true)
	} else {
		u.busy = false
		u.state = UpdateStateAvailable
	}
	d := u.statusLocked()
	u.mu.Unlock()
	u.emit()

	if !auto && !manual {
		u.notifyAvailable(ctx, rel)
	}
	return d, nil
}

// ---- install --------------------------------------------------------------

// startInstallLocked marks the install as running and starts it. u.mu is held
// and u.busy is set (or is set here); the caller emits the status afterwards.
func (u *updater) startInstallLocked(ctx context.Context, rel update.Release, target string, auto bool) {
	u.busy = true
	u.state = UpdateStateDownloading
	u.errText = ""
	u.wg.Add(1)
	go u.install(ctx, rel, target, auto)
}

// install downloads, verifies, unpacks and applies a release, then publishes
// the result. A failure leaves the release set, so it can be tried again.
func (u *updater) install(ctx context.Context, rel update.Release, target string, auto bool) {
	err := u.doInstall(ctx, rel, target)

	u.mu.Lock()
	u.busy = false
	if err != nil {
		u.s.log.Warn("update install failed", "version", rel.Tag, "error", err)
		u.state = UpdateStateError
		u.errText = updateErrorText(err)
		switch {
		case errors.Is(err, update.ErrManagedInstall):
			u.notInstallable = UpdateManaged
		case errors.Is(err, update.ErrNotWritable):
			u.notInstallable = UpdateNotWritable
		case errors.Is(err, update.ErrNotInstallable):
			u.notInstallable = UpdateUnsupported
		}
	} else {
		u.state = UpdateStateInstalled
		u.errText = ""
		u.target = target
	}
	u.mu.Unlock()
	u.emit()
	// What the shutdown waits for (Service.Close) is the work on the disk. The
	// notification below goes through the bounded dispatcher and is not part
	// of it.
	u.wg.Done()

	if err == nil && auto {
		u.notifyInstalled(ctx, rel)
	}
}

func (u *updater) doInstall(ctx context.Context, rel update.Release, target string) error {
	work, err := os.MkdirTemp(u.tempDir, "tokenmetrics-update-")
	if err != nil {
		return fmt.Errorf("create work directory: %w", err)
	}
	defer os.RemoveAll(work)

	dl, err := u.client.Download(ctx, rel, u.goos, u.goarch, work)
	if err != nil {
		return err
	}
	srcDir := filepath.Join(work, "extracted")
	if err := u.ops.Extract(dl.Path, srcDir, update.Limits{}); err != nil {
		return err
	}
	_ = os.Remove(dl.Path)
	return u.ops.Apply(srcDir, target)
}

// ---- notifications --------------------------------------------------------

func (u *updater) send(ctx context.Context, m notify.Message) bool {
	p := u.notifier.Load()
	if p == nil {
		return false
	}
	if err := (*p).Notify(ctx, m); err != nil {
		u.s.log.Warn("update notification failed", "error", err)
		return false
	}
	return true
}

// notifyAvailable tells the user about a release once. Only a delivered
// notification counts as sent.
func (u *updater) notifyAvailable(ctx context.Context, rel update.Release) {
	st, err := u.load(ctx)
	if err != nil || st.NotifiedVersion == rel.Tag {
		return
	}
	ok := u.send(ctx, notify.Message{
		ID:    "update-" + rel.Tag,
		Title: "Güncelleme var",
		Body:  fmt.Sprintf("TokenMetrics %s yayınlandı. Ayarlar > Güncelleme bölümünden yükleyebilirsiniz.", rel.Tag),
	})
	if !ok {
		return
	}
	if _, err := u.modify(ctx, func(s *updateStored) { s.NotifiedVersion = rel.Tag }); err != nil {
		u.s.log.Warn("save notified update version", "error", err)
	}
}

func (u *updater) notifyInstalled(ctx context.Context, rel update.Release) {
	u.send(ctx, notify.Message{
		ID:    "update-ready-" + rel.Tag,
		Title: "Güncelleme hazır",
		Body:  fmt.Sprintf("TokenMetrics %s hazır; yeniden başlatınca geçerli olur.", rel.Tag),
	})
}

// ---- scheduling -----------------------------------------------------------

// nextCheckDelay says when the scheduled check is due and whether there is
// one at all (not with the updates off, nor in a development build).
//
// At startup (and after the settings changed) a check that ran within the last
// 24 hours is not repeated: the next one is due 24 hours after it. Otherwise
// the first check runs UpdateStartupDelay after startup. After a check the next
// one is due 24 hours after the last successful one, or UpdateRetryDelay after a
// failed one.
func (u *updater) nextCheckDelay(ctx context.Context, startup bool) (time.Duration, bool, error) {
	st, err := u.load(ctx)
	if err != nil {
		return 0, false, err
	}
	u.mu.Lock()
	dev, last, failed := u.devBuild, u.lastCheck, u.lastFailed
	u.mu.Unlock()
	if st.Mode == UpdateModeOff || dev {
		return 0, false, nil
	}
	now := u.s.now()
	fresh := !last.IsZero() && last.Before(now.Add(time.Second)) && now.Sub(last) < UpdateCheckInterval
	switch {
	case !startup && failed:
		return UpdateRetryDelay, true, nil
	case fresh:
		return UpdateCheckInterval - now.Sub(last), true, nil
	case startup:
		return UpdateStartupDelay, true, nil
	default:
		return UpdateCheckInterval, true, nil
	}
}

func (u *updater) wakeScheduler() {
	select {
	case u.wake <- struct{}{}:
	default:
	}
}

// ---- errors ---------------------------------------------------------------

// updateErrorText turns an update error into a Turkish message. Known
// failures (sentinel errors, HTTP statuses, network errors) get their own
// text; anything else gets a generic one. The raw error never reaches the
// user (it can hold URLs and paths); callers log it.
func updateErrorText(err error) string {
	var se *update.StatusError
	var ne net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "İşlem iptal edildi."
	case errors.Is(err, context.DeadlineExceeded):
		return "Güncelleme sunucusu zamanında yanıt vermedi."
	case errors.As(err, &se):
		if se.StatusCode == 403 || se.StatusCode == 429 {
			return "GitHub istek sınırı aşıldı; bir süre sonra tekrar deneyin."
		}
		return fmt.Sprintf("Sürüm bilgisi alınamadı (HTTP %d).", se.StatusCode)
	case errors.Is(err, update.ErrChecksum):
		return "İndirilen dosya doğrulanamadı (SHA-256 uyuşmuyor); güncelleme kurulmadı."
	case errors.Is(err, update.ErrChecksumMissing), errors.Is(err, update.ErrChecksumFormat), errors.Is(err, update.ErrNoChecksums):
		return "Sürümün SHA256SUMS.txt dosyası eksik ya da geçersiz; güncelleme kurulmadı."
	case errors.Is(err, update.ErrNoAsset):
		return "Bu platform için bir sürüm dosyası yok."
	case errors.Is(err, update.ErrSizeMismatch):
		return "İndirilen dosyanın boyutu beklenenle uyuşmuyor; güncelleme kurulmadı."
	case errors.Is(err, update.ErrTooLarge):
		return "Sürüm dosyası izin verilen boyutu aşıyor; güncelleme kurulmadı."
	case errors.Is(err, update.ErrInsecureURL), errors.Is(err, update.ErrHostNotAllowed), errors.Is(err, update.ErrTooManyRedirects):
		return "İzin verilmeyen bir adrese yönlendirildi; güncelleme durduruldu."
	case errors.Is(err, update.ErrUnsupportedArchive), errors.Is(err, update.ErrDestNotEmpty), errors.Is(err, update.ErrUnsafePath),
		errors.Is(err, update.ErrUnsafeSymlink), errors.Is(err, update.ErrUnsupportedEntry), errors.Is(err, update.ErrArchiveLimit),
		errors.Is(err, update.ErrDuplicateEntry):
		return "Sürüm arşivi güvenli biçimde açılamadı; güncelleme kurulmadı."
	case errors.Is(err, update.ErrNoPayload):
		return "Sürüm arşivinde bu platform için uygulama bulunamadı."
	case errors.Is(err, update.ErrSignature):
		return "Yeni sürümün kod imzası doğrulanamadı; güncelleme kurulmadı."
	case errors.Is(err, update.ErrManagedInstall):
		return "Uygulama bir paket yöneticisi ya da AppImage tarafından yönetiliyor; güncellemeyi o araçla yapın ya da sürüm sayfasından indirin."
	case errors.Is(err, update.ErrNotWritable):
		return "Uygulamanın bulunduğu klasöre yazılamıyor; güncellemeyi sürüm sayfasından elle indirin."
	case errors.Is(err, update.ErrNotInstallable):
		return "Bu kurulum yerinde güncellenemez; güncellemeyi sürüm sayfasından elle indirin."
	case errors.As(err, &ne):
		// Offline, DNS, refused or reset connection, TLS failure. Last of
		// the specific cases: a refused redirect arrives wrapped in a
		// *url.Error, which is a net.Error too, and must keep its own text.
		return "GitHub'a ulaşılamadı; internet bağlantınızı kontrol edin."
	default:
		return "Güncelleme sırasında beklenmeyen bir hata oluştu; ayrıntı günlükte."
	}
}

// notInstallableText words why a release cannot be installed in place.
func notInstallableText(reason string) string {
	switch reason {
	case UpdateManaged:
		return updateErrorText(update.ErrManagedInstall)
	case UpdateNotWritable:
		return updateErrorText(update.ErrNotWritable)
	default:
		return updateErrorText(update.ErrNotInstallable)
	}
}

// ---- release page ---------------------------------------------------------

// validReleaseURL reports whether raw is a page of this project's releases:
// https, github.com, the releases path of the repository and no path tricks.
func validReleaseURL(raw string) bool {
	if !strings.HasPrefix(raw, ReleasePagePrefix) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.User != nil {
		return false
	}
	if strings.ContainsAny(raw, "\\\r\n\t ") {
		return false
	}
	p := strings.TrimSuffix(u.Path, "/")
	return strings.HasPrefix(u.Path, "/muhammetsafak/TokenMetrics/releases/") && path.Clean(p) == p
}

// ---- Service API ----------------------------------------------------------

// SetUpdateObserver sets the function that receives every status change (the
// update:status event). It must not block. nil removes it.
func (s *Service) SetUpdateObserver(fn func(UpdateStatusDTO)) {
	s.upd.mu.Lock()
	s.upd.observer = fn
	s.upd.mu.Unlock()
}

// SetUpdateNotifier sets the notifier of the update messages. nil removes it:
// no delivery starts afterwards. It never waits.
func (s *Service) SetUpdateNotifier(n notify.Notifier) {
	if n == nil {
		s.upd.notifier.Store(nil)
		return
	}
	s.upd.notifier.Store(&n)
}

// UpdateStatus returns the state of the updater.
func (s *Service) UpdateStatus(ctx context.Context) (UpdateStatusDTO, error) {
	if _, err := s.upd.load(ctx); err != nil {
		return UpdateStatusDTO{}, err
	}
	return s.upd.status(), nil
}

// UpdateSettings returns the update configuration.
func (s *Service) UpdateSettings(ctx context.Context) (UpdateSettingsDTO, error) {
	st, err := s.upd.load(ctx)
	if err != nil {
		return UpdateSettingsDTO{}, err
	}
	return st.dto(), nil
}

// SetUpdateSettings saves the mode, the channel and the skipped version (the
// last check time is kept). Changing the channel invalidates the last check,
// so the next scheduled one runs soon; switching to "auto" installs an update
// that is already available.
func (s *Service) SetUpdateSettings(ctx context.Context, in UpdateSettingsDTO) (UpdateSettingsDTO, error) {
	if !validUpdateMode(in.Mode) {
		return UpdateSettingsDTO{}, errors.New("Geçersiz güncelleme modu.")
	}
	skipped := strings.TrimSpace(in.SkippedVersion)
	if !validVersionTag(skipped) {
		return UpdateSettingsDTO{}, errors.New("Geçersiz sürüm.")
	}
	u := s.upd
	var betaChanged bool
	st, err := u.modify(ctx, func(cur *updateStored) {
		betaChanged = cur.Beta != in.Beta
		cur.Mode, cur.Beta, cur.SkippedVersion = in.Mode, in.Beta, skipped
		if betaChanged {
			cur.LastCheck = ""
		}
	})
	if err != nil {
		return UpdateSettingsDTO{}, err
	}

	changed := false
	if betaChanged {
		// What was found belongs to the old channel.
		u.mu.Lock()
		if !u.busy && (u.state == UpdateStateAvailable || u.state == UpdateStateError || u.state == UpdateStateUpToDate) {
			u.state, u.rel, u.notInstallable, u.errText = UpdateStateIdle, nil, "", ""
			if u.devBuild {
				u.state = UpdateStateDevBuild
			}
			changed = true
		}
		u.mu.Unlock()
	}
	if changed {
		u.emit()
	}
	u.wakeScheduler()
	if st.Mode == UpdateModeAuto {
		u.autoInstallAvailable(ctx, st)
	}
	return st.dto(), nil
}

// autoInstallAvailable installs the release that is already available, when
// the mode has just become "auto".
func (u *updater) autoInstallAvailable(ctx context.Context, st updateStored) {
	target, reason := u.installability()
	if reason != "" {
		return
	}
	u.mu.Lock()
	if u.busy || u.state != UpdateStateAvailable || u.rel == nil || u.rel.Tag == st.SkippedVersion {
		u.mu.Unlock()
		return
	}
	u.startInstallLocked(ctx, *u.rel, target, true)
	u.mu.Unlock()
	u.emit()
}

// CheckForUpdates is the user's explicit "check now": it looks for a newer
// release in every mode, "off" included (that mode stops only the scheduled
// checks; PRD, user decision 2026-11-13). It is never called by the
// application itself. A development build answers with the "dev_build" state
// and makes no request.
func (s *Service) CheckForUpdates(ctx context.Context) (UpdateStatusDTO, error) {
	return s.upd.check(ctx, checkRequested)
}

// runScheduledUpdateCheck is the check the background timer runs (never the
// user's): it makes no request with the updates off, honors the skipped version and notifies once
// per release.
func (s *Service) runScheduledUpdateCheck(ctx context.Context) {
	if _, err := s.upd.check(ctx, checkScheduled); err != nil {
		s.log.Warn("scheduled update check", "error", err)
	}
}

// InstallUpdate starts the download and installation of the available release
// and returns at once; the progress arrives as status changes.
func (s *Service) InstallUpdate(ctx context.Context) error {
	u := s.upd
	target, reason := u.installability()
	u.mu.Lock()
	switch {
	case u.busy:
		u.mu.Unlock()
		return errors.New("Başka bir güncelleme işlemi sürüyor.")
	case u.rel == nil || (u.state != UpdateStateAvailable && u.state != UpdateStateError):
		u.mu.Unlock()
		return errors.New("Kurulacak bir güncelleme yok.")
	case reason != "":
		u.mu.Unlock()
		return errors.New(notInstallableText(reason))
	}
	u.notInstallable = ""
	u.startInstallLocked(ctx, *u.rel, target, false)
	u.mu.Unlock()
	u.emit()
	return nil
}

// SkipUpdate stops offering the release with this tag.
func (s *Service) SkipUpdate(ctx context.Context, version string) error {
	version = strings.TrimSpace(version)
	if version == "" || !validVersionTag(version) {
		return errors.New("Geçersiz sürüm.")
	}
	u := s.upd
	u.mu.Lock()
	busy := u.busy
	u.mu.Unlock()
	if busy {
		return errors.New("Güncelleme işlemi sürüyor.")
	}
	if _, err := u.modify(ctx, func(st *updateStored) { st.SkippedVersion = version }); err != nil {
		return err
	}
	u.mu.Lock()
	changed := false
	if u.rel != nil && u.rel.Tag == version && !u.busy && (u.state == UpdateStateAvailable || u.state == UpdateStateError) {
		u.state, u.rel, u.notInstallable, u.errText = UpdateStateIdle, nil, "", ""
		changed = true
	}
	u.mu.Unlock()
	if changed {
		u.emit()
	}
	return nil
}

// ReleasePageURL returns the release page of the available or installed
// release. It refuses an address outside the project's releases.
func (s *Service) ReleasePageURL() (string, error) {
	u := s.upd
	u.mu.Lock()
	var raw string
	if u.rel != nil {
		raw = u.rel.URL
	}
	u.mu.Unlock()
	if raw == "" {
		return "", errors.New("Açılacak bir sürüm sayfası yok.")
	}
	if !validReleaseURL(raw) {
		return "", errors.New("Sürüm sayfası adresi geçersiz.")
	}
	return raw, nil
}

// PrepareRestart returns the application path to start once the application
// has quit, for an installed update. The caller shuts down and starts it (see
// update.Restart: the new process needs the single-instance lock, which the
// running one holds until it is gone).
func (s *Service) PrepareRestart() (target string, err error) {
	u := s.upd
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.state != UpdateStateInstalled || u.target == "" {
		return "", errors.New("Yeniden başlatılacak bir güncelleme yok.")
	}
	return u.target, nil
}

// CleanupUpdateLeftovers removes what a previous update left next to the
// application (the old installation, unfinished staging files). Call it once
// at startup; the failure is for the log only.
func (s *Service) CleanupUpdateLeftovers() error {
	u := s.upd
	target, err := u.ops.ResolveTarget()
	if err != nil {
		return err
	}
	return u.ops.CleanupOld(target)
}

// waitUpdates waits for a running installation. Its context is the
// application's, so it ends soon after the application starts to close.
func (s *Service) waitUpdates() { s.upd.wg.Wait() }
