<script lang="ts">
  import { onMount } from 'svelte'
  import { api, errorMessage, type UpdateMode, type UpdateSettingsData } from '../../lib/api'
  import { formatAgo, formatDateTime, versionLabel } from '../../lib/format'
  import { updateStatus } from '../../lib/stores'
  import { createUpdateRunner } from '../../lib/updateActions.svelte'

  const MODES: { id: UpdateMode; label: string; hint: string }[] = [
    {
      id: 'off',
      label: 'Kapalı',
      hint: 'Kendiliğinden kontrol yapılmaz ve ağa istek atılmaz. "Şimdi kontrol et" yine çalışır.',
    },
    {
      id: 'ask',
      label: 'Sor',
      hint: 'Günde bir kez kontrol edilir. Yeni sürüm varsa haber verilir; kurulumu siz başlatırsınız.',
    },
    {
      id: 'auto',
      label: 'Otomatik',
      hint: 'Yeni sürüm kendiliğinden indirilir ve kurulur. Geçerli olması için uygulamayı yeniden başlatmanız gerekir.',
    },
  ]

  // Why an available update cannot be installed from inside the app.
  const NOT_INSTALLABLE: Record<string, string> = {
    not_writable:
      'Uygulamanın kurulu olduğu klasöre yazılamadığı için güncelleme buradan kurulamıyor. Yeni sürümü release sayfasından indirebilirsiniz.',
    managed:
      'Bu kurulum bir paket yöneticisi ya da AppImage tarafından yönetiliyor; güncellemeyi o yoldan yapın ya da yeni sürümü release sayfasından indirin.',
    unsupported:
      'Çalışan uygulama bu platformda yerinde güncellenemiyor. Yeni sürümü release sayfasından indirebilirsiniz.',
  }
  const NOT_INSTALLABLE_FALLBACK =
    'Bu güncelleme buradan kurulamıyor. Yeni sürümü release sayfasından indirebilirsiniz.'

  let settings = $state<UpdateSettingsData | null>(null)
  let loadError = $state('')
  let saving = $state(false)
  let saveError = $state('')
  let saveNotice = $state('')

  const runner = createUpdateRunner()

  let now = $state(Date.now())

  const status = $derived($updateStatus)
  const phase = $derived(status?.state ?? '')
  const working = $derived(runner.busy !== '' || phase === 'checking' || phase === 'downloading')
  const modeHint = $derived(MODES.find((m) => m.id === settings?.mode)?.hint ?? '')
  // An update that cannot be installed here: offered as found, or the failed install of one. Both point to the release page.
  const manualOnly = $derived(
    !!status?.notInstallable && (phase === 'available' || phase === 'error'),
  )
  // An error that left a release behind failed while installing it; retrying installs again.
  const retryInstalls = $derived(phase === 'error' && !!status?.latestVersion && !status?.notInstallable)

  async function load() {
    loadError = ''
    try {
      const [s, st] = await Promise.all([api.updateSettings(), api.updateStatus()])
      settings = s
      // The event is the newer truth once it has arrived; this only fills the first gap.
      if ($updateStatus === null) updateStatus.set(st)
    } catch (e) {
      loadError = errorMessage(e)
    }
  }

  onMount(() => {
    void load()
    const tick = setInterval(() => (now = Date.now()), 30_000)
    return () => clearInterval(tick)
  })

  /** Saves a change of the mode or the channel; the skipped version is re-read so it is never overwritten with a stale one. */
  async function save(patch: Partial<Pick<UpdateSettingsData, 'mode' | 'beta'>>): Promise<boolean> {
    saving = true
    saveError = ''
    saveNotice = ''
    try {
      const current = await api.updateSettings()
      settings = await api.setUpdateSettings({ ...current, ...patch })
      saveNotice = 'Kaydedildi.'
      return true
    } catch (e) {
      saveError = errorMessage(e)
      return false
    } finally {
      saving = false
    }
  }

  async function setBeta(input: HTMLInputElement) {
    // The box is not bound to the stored value: put it back when the save failed.
    if (!(await save({ beta: input.checked })) && settings) input.checked = settings.beta
  }

  // The event is the single source of the status; the answer of a call adds nothing to it. Only the very first
  // status may come from an answer, when no snapshot or event has arrived yet.
  async function check() {
    await runner.run('check', async () => {
      const r = await api.checkForUpdates()
      if ($updateStatus === null) updateStatus.set(r)
    })
  }
  const install = () => runner.run('install', () => api.installUpdate())
  const restart = () => runner.run('restart', () => api.restartToUpdate())
  const openRelease = () => runner.run('open', () => api.openReleasePage())
  const retry = () => (retryInstalls ? install() : check())

  async function skip() {
    if (!(await runner.run('skip', () => api.skipUpdate(status?.latestVersion ?? '')))) return
    // The skipped version is stored by the backend: read it back for the note below.
    try {
      settings = await api.updateSettings()
    } catch {
      // The note stays as it was; the next load or save refreshes it.
    }
  }
</script>

<div class="view">
  <p class="muted intro">
    Uygulama yeni sürümleri GitHub Releases üzerinden bulur. İndirilen arşiv, release'teki SHA-256 toplamıyla doğrulanır;
    yeni sürüm uygulama yeniden başlatıldığında geçerli olur.
  </p>

  {#if loadError}
    <section class="card state error" role="alert">
      <h2>Güncelleme bilgisi yüklenemedi</h2>
      <p>{loadError}</p>
      <button type="button" class="btn" onclick={load}>Yeniden dene</button>
    </section>
  {:else if !settings || !status}
    <p class="muted" aria-busy="true">Yükleniyor…</p>
  {:else}
    <section class="card block" aria-labelledby="upd-version">
      <div class="head">
        <h3 id="upd-version">Sürüm</h3>
        <button type="button" class={['btn', { spinning: phase === 'checking' }]} disabled={working || phase === 'dev_build'} onclick={check}>
          <svg class="refresh" viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">
            <path d="M20 11a8 8 0 0 0-14.4-4.4L4 8.5" />
            <path d="M4 4v4.5h4.5" />
            <path d="M4 13a8 8 0 0 0 14.4 4.4L20 15.5" />
            <path d="M20 20v-4.5h-4.5" />
          </svg>
          {phase === 'checking' || runner.busy === 'check' ? 'Kontrol ediliyor…' : 'Şimdi kontrol et'}
        </button>
      </div>

      <dl class="facts">
        <div>
          <dt>Mevcut sürüm</dt>
          <dd class="mono">{versionLabel(status.currentVersion)}</dd>
        </div>
        <div>
          <dt>Son kontrol</dt>
          <dd>
            {#if status.lastCheckMs > 0}
              <span title={formatDateTime(status.lastCheckMs)}>{formatAgo(status.lastCheckMs, now)}</span>
            {:else}
              Henüz kontrol edilmedi
            {/if}
          </dd>
        </div>
      </dl>

      <div class="result" aria-live="polite">
        {#if phase === 'dev_build'}
          <p class="muted">Geliştirme sürümü, güncelleme kontrolü yapılmaz.</p>
        {:else if phase === 'checking'}
          <p class="progress" role="status"><span class="spinner" aria-hidden="true"></span>Güncellemeler kontrol ediliyor…</p>
        {:else if phase === 'up_to_date'}
          <p class="callout ok"><span aria-hidden="true">●</span><span class="body"><strong>Güncel.</strong> TokenMetrics'in en son sürümünü kullanıyorsunuz.</span></p>
        {:else if manualOnly || phase === 'available'}
          <div class="found">
            <p class="found-title">Yeni sürüm: <span class="mono">{versionLabel(status.latestVersion)}</span></p>
            {#if manualOnly}
              <p class="callout warn">
                <span aria-hidden="true">▲</span>
                <span class="body">{NOT_INSTALLABLE[status.notInstallable] ?? NOT_INSTALLABLE_FALLBACK}</span>
              </p>
              <div class="actions">
                <button type="button" class="btn btn-primary" disabled={working} onclick={openRelease}>Release sayfasını aç</button>
                <button type="button" class="btn" disabled={working} onclick={skip}>Bu sürümü atla</button>
              </div>
            {:else}
              <div class="actions">
                <button type="button" class="btn btn-primary" disabled={working} onclick={install}>Kur</button>
                <button type="button" class="btn" disabled={working} onclick={skip}>Bu sürümü atla</button>
                <button type="button" class="btn" disabled={working} onclick={openRelease}>Sürüm notları</button>
              </div>
            {/if}
          </div>
        {:else if phase === 'downloading'}
          <p class="progress" role="status">
            <span class="spinner" aria-hidden="true"></span>{versionLabel(status.latestVersion)} indiriliyor ve kuruluyor…
          </p>
        {:else if phase === 'installed'}
          <div class="found">
            <p class="callout ok">
              <span aria-hidden="true">●</span>
              <span class="body">
                <strong>{versionLabel(status.latestVersion)} kuruldu.</strong> Yeni sürüm, uygulama yeniden başlatıldığında geçerli olur.
              </span>
            </p>
            <div class="actions">
              <button type="button" class="btn btn-primary" disabled={runner.busy === 'restart'} onclick={restart}>Yeniden başlat</button>
              <button type="button" class="btn" disabled={runner.busy === 'restart'} onclick={openRelease}>Sürüm notları</button>
            </div>
          </div>
        {:else if phase === 'error'}
          <div class="found">
            <p class="callout error" role="alert"><span aria-hidden="true">■</span><span class="body">{status.error}</span></p>
            <div class="actions">
              <button type="button" class="btn" disabled={working} onclick={retry}>Tekrar dene</button>
            </div>
          </div>
        {:else}
          <p class="muted">Henüz kontrol edilmedi.</p>
        {/if}

        {#if runner.error}
          <p class="callout error" role="alert"><span aria-hidden="true">■</span><span class="body">{runner.error}</span></p>
        {/if}
        {#if settings.skippedVersion && !manualOnly && phase !== 'available'}
          <p class="muted note">
            Atlanan sürüm: <span class="mono">{versionLabel(settings.skippedVersion)}</span>. Otomatik kontroller bu sürümü önermez;
            "Şimdi kontrol et" yine listeler.
          </p>
        {/if}
      </div>
    </section>

    <section class="card block" aria-labelledby="upd-settings">
      <h3 id="upd-settings">Ayarlar</h3>

      <div class="field">
        <span class="label" id="upd-mode-label">Güncelleme modu</span>
        <div class="seg" role="group" aria-labelledby="upd-mode-label">
          {#each MODES as m (m.id)}
            <button type="button" aria-pressed={settings.mode === m.id} disabled={saving} onclick={() => settings && settings.mode !== m.id && save({ mode: m.id })}>{m.label}</button>
          {/each}
        </div>
        <p class="hint" id="upd-mode-hint">{modeHint}</p>
      </div>

      <div class="field">
        <label class="check">
          <input
            type="checkbox"
            checked={settings.beta}
            disabled={saving}
            aria-describedby="upd-beta-hint"
            onchange={(e) => setBeta(e.currentTarget)}
          />
          Beta sürümleri al
        </label>
        <p class="hint" id="upd-beta-hint">Kararlı sürümlerin yanında deneme (beta) sürümleri de önerilir. Kanal değişince bir sonraki kontrol kısa süre içinde yapılır.</p>
      </div>

      <div class="status" aria-live="polite">
        {#if saveError}
          <p class="callout error" role="alert"><span aria-hidden="true">■</span><span class="body">{saveError}</span></p>
        {:else if saveNotice}
          <p class="callout ok"><span aria-hidden="true">●</span><span class="body">{saveNotice}</span></p>
        {/if}
      </div>
    </section>
  {/if}
</div>

<style>
  .intro {
    font-size: 0.9rem;
  }
  .block {
    display: grid;
    gap: 14px;
  }
  .head {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    justify-content: space-between;
    gap: 8px 12px;
  }
  h3 {
    font-family: var(--font-display);
    font-size: 16px;
    font-weight: 600;
  }
  .facts {
    display: flex;
    flex-wrap: wrap;
    gap: 8px 32px;
    margin: 0;
    font-size: 0.9rem;
  }
  .facts dt {
    font-size: 12px;
    font-weight: 500;
    color: var(--text-3);
  }
  .facts dd {
    margin: 2px 0 0;
  }
  .result {
    display: grid;
    gap: 12px;
    min-width: 0;
  }
  .found {
    display: grid;
    gap: 10px;
    justify-items: start;
  }
  .found > .callout {
    justify-self: stretch;
  }
  .found-title {
    font-weight: 600;
  }
  .progress {
    display: flex;
    align-items: center;
    gap: 10px;
  }
  .spinner {
    flex: none;
    width: 16px;
    height: 16px;
    border: 2px solid var(--border-strong);
    border-top-color: var(--accent);
    border-radius: 50%;
  }
  .field .seg {
    justify-self: start;
  }
  .note {
    font-size: 0.85rem;
  }
  .status:empty {
    display: none;
  }
  .refresh {
    flex: none;
  }

  @media (prefers-reduced-motion: no-preference) {
    .spinner {
      animation: spin 0.9s linear infinite;
    }
    .spinning .refresh {
      animation: spin 1s linear infinite;
    }
  }
  @keyframes spin {
    to {
      transform: rotate(360deg);
    }
  }
</style>
