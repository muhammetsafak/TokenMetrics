<script lang="ts">
  import '../lib/forms.css'
  import { api } from '../lib/api'
  import { versionLabel } from '../lib/format'
  import { createUpdateRunner } from '../lib/updateActions.svelte'
  import { dismissUpdateBanner, openUpdateSettings, updateBanner } from '../lib/stores'

  const runner = createUpdateRunner()

  const st = $derived($updateBanner)
  const installed = $derived(st?.state === 'installed')

  // The banner leaves with the status; the failure of a call that did not change it stays until the next attempt.
  $effect(() => {
    if (!$updateBanner) runner.clearError()
  })
</script>

{#if st}
  <section class="update" aria-label="Uygulama güncellemesi">
    <svg class="icon" viewBox="0 0 24 24" width="18" height="18" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">
      <path d="M12 3v12" />
      <path d="m7 10 5 5 5-5" />
      <path d="M5 20h14" />
    </svg>
    <div class="msg">
      <p role="status">
        {#if installed}
          <strong>{versionLabel(st.latestVersion)} kuruldu.</strong> Yeni sürüm, uygulama yeniden başlatıldığında geçerli olur.
        {:else if st.notInstallable}
          <strong>Yeni sürüm var: {versionLabel(st.latestVersion)}.</strong> Bu kurulum uygulama içinden güncellenemiyor; release sayfasından indirebilirsiniz.
        {:else}
          <strong>Yeni sürüm hazır: {versionLabel(st.latestVersion)}.</strong>
        {/if}
      </p>
      {#if runner.error}
        <p class="err" role="alert">{runner.error}</p>
      {/if}
    </div>
    <div class="actions">
      {#if installed}
        <button type="button" class="btn btn-primary btn-small" disabled={runner.busy === 'restart'} onclick={() => runner.run('restart', () => api.restartToUpdate())}>Yeniden başlat</button>
      {:else if st.notInstallable}
        <button type="button" class="btn btn-primary btn-small" disabled={runner.busy !== ''} onclick={() => runner.run('open', () => api.openReleasePage())}>Release sayfasını aç</button>
      {:else}
        <button type="button" class="btn btn-primary btn-small" disabled={runner.busy !== ''} onclick={() => runner.run('install', () => api.installUpdate())}>Kur</button>
      {/if}
      <button type="button" class="btn btn-small" disabled={runner.busy === 'restart'} onclick={openUpdateSettings}>Ayrıntılar</button>
      <button
        type="button"
        class="close"
        aria-label="Bu oturum için gizle"
        title="Bu oturum için gizle"
        disabled={runner.busy === 'restart'}
        onclick={() => dismissUpdateBanner(st)}
      >
        <svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true" focusable="false">
          <path d="M6 6l12 12M18 6 6 18" />
        </svg>
      </button>
    </div>
  </section>
{/if}

<style>
  /* Same band as the warning bands of the shell, in the accent tone. */
  .update {
    --tone: var(--accent);
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 10px 12px;
    padding: 12px 16px;
    border: 1px solid color-mix(in srgb, var(--tone) 35%, transparent);
    border-radius: var(--radius-sm);
    background: color-mix(in srgb, var(--tone) 8%, var(--surface));
    font-size: 0.88rem;
    min-width: 0;
  }
  .icon {
    flex: none;
    color: var(--tone);
  }
  .msg {
    flex: 1 1 240px;
    min-width: 0;
    overflow-wrap: anywhere;
  }
  .err {
    margin-top: 4px;
    color: var(--critical-text);
  }
  .actions {
    display: flex;
    flex-wrap: wrap;
    align-items: center;
    gap: 8px;
  }
  .close {
    display: inline-flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 28px;
    padding: 0;
    border: 0;
    border-radius: var(--radius-sm);
    background: none;
    color: var(--text-2);
  }
  .close:hover:not(:disabled) {
    background: var(--hover);
    color: var(--text);
  }
  .close:disabled {
    opacity: 0.6;
    cursor: default;
  }
</style>
