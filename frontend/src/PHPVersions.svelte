<script lang="ts">
  // Tarjeta "Versiones de PHP" de Configuración: descargar y borrar versiones.
  // Sintaxis clásica de Svelte (sin runes), ver CLAUDE.md.
  import { onMount, onDestroy } from 'svelte'
  import {
    GetPHPVersions, GetPHPReleases, InstallPHP, GetPHPDownload, CancelPHPDownload, RemovePHP,
  } from '../wailsjs/go/main/App.js'
  import { EventsOn } from '../wailsjs/runtime/runtime.js'
  import type { services } from '../wailsjs/go/models'
  import { t, tr } from './i18n'

  let installed: services.PHPVersion[] = []
  let releases: services.PHPRelease[] | null = null // null = todavía no se pidió la lista
  let loading = false
  let dl: services.PHPDownload | null = null        // descarga en curso (name '' = ninguna)
  let confirming = ''                               // versión que se está por borrar
  let msg = ''
  let msgIsError = false

  $: downloading = !!dl?.name
  $: percent = dl && dl.total > 0 ? Math.floor((dl.received * 100) / dl.total) : 0

  // "php-8.3.38-nts-..." -> "8.3.38"
  const versionOf = (name: string) => name.match(/^php-([\d.]+)/)?.[1] ?? name
  const mb = (bytes: number) => (bytes / 1024 / 1024).toFixed(0) + ' MB'

  function show(text: string, isError: boolean) {
    msg = text
    msgIsError = isError
  }

  async function loadInstalled() {
    installed = (await GetPHPVersions()) ?? []
  }

  async function loadReleases() {
    loading = true
    msg = ''
    try {
      releases = (await GetPHPReleases()) ?? []
    } catch (e) {
      show(String(e), true)
    } finally {
      loading = false
    }
  }

  async function install(r: services.PHPRelease) {
    msg = ''
    try {
      await InstallPHP(r.name)
      show(tr('phpdl.done', { version: r.version }), false)
      if (releases) releases = releases.map((x) => (x.name === r.name ? { ...x, installed: true } : x))
    } catch (e) {
      show(String(e), true)
    }
    await loadInstalled()
  }

  async function remove(name: string) {
    msg = ''
    confirming = ''
    try {
      await RemovePHP(name)
      if (releases) releases = releases.map((x) => (x.name === name ? { ...x, installed: false } : x))
    } catch (e) {
      show(String(e), true)
    }
    await loadInstalled()
  }

  let off: (() => void) | null = null
  onMount(async () => {
    // La descarga sigue aunque se cambie de pestaña: al volver se retoma el avance.
    off = EventsOn('php:download', async (d: services.PHPDownload) => {
      const ended = downloading && !d.name
      dl = d
      if (ended) await loadInstalled()
    })
    await loadInstalled()
    dl = await GetPHPDownload()
  })
  onDestroy(() => off?.())
</script>

<div class="card">
  <div class="card-title">{$t('phpdl.title')}</div>
  <div class="body">
    <p class="muted small">{$t('phpdl.help')}</p>

    {#each installed as v (v.name)}
      <div class="line">
        {#if confirming === v.name}
          <span class="warn">{$t('phpdl.confirm', { version: v.version || v.name })}</span>
          <span class="spacer"></span>
          <button class="danger small" on:click={() => remove(v.name)}>{$t('phpdl.yesRemove')}</button>
          <button class="ghost small" on:click={() => (confirming = '')}>{$t('common.cancel')}</button>
        {:else}
          <strong>{v.version || v.name}</strong>
          <span class="muted">{v.nts ? 'NTS' : 'TS'}</span>
          <span class="spacer"></span>
          {#if v.selected}
            <span class="ok">{$t('phpdl.current')}</span>
          {:else}
            <button class="ghost small" on:click={() => (confirming = v.name)}>{$t('phpdl.remove')}</button>
          {/if}
        {/if}
      </div>
    {/each}

    {#if dl && dl.name}
      <div class="progress">
        <span>
          {dl.step === 'install'
            ? $t('phpdl.installing', { version: versionOf(dl.name) })
            : $t('phpdl.progress', { version: versionOf(dl.name), percent, total: dl.total ? mb(dl.total) : '…' })}
        </span>
        <span class="spacer"></span>
        <button class="small" on:click={() => CancelPHPDownload()}>{$t('common.cancel')}</button>
      </div>
      <progress max="100" value={dl.step === 'install' ? undefined : percent}></progress>
    {/if}

    {#if releases}
      <div class="releases">
        {#each releases as r (r.name)}
          <div class="line">
            <strong>{r.version}</strong>
            <span class="muted">{r.size}</span>
            <span class="spacer"></span>
            {#if r.installed}
              <span class="muted">{$t('phpdl.installed')}</span>
            {:else}
              <button class="outline small" on:click={() => install(r)} disabled={downloading}>{$t('phpdl.download')}</button>
            {/if}
          </div>
        {/each}
      </div>
    {:else}
      <button class="outline find" on:click={loadReleases} disabled={loading}>
        {loading ? $t('phpdl.loading') : $t('phpdl.find')}
      </button>
    {/if}

    {#if msg}<p class={msgIsError ? 'error' : 'ok'}>{msg}</p>{/if}
  </div>
</div>

<style>
  .body {
    padding: 0.2rem 1rem 0.8rem;
  }
  .small {
    font-size: 0.92em;
  }
  p.small {
    margin: 0 0 0.6rem;
  }
  .line,
  .progress {
    display: flex;
    align-items: center;
    gap: 0.6rem;
    min-height: 2.1rem;
  }
  .spacer {
    flex: 1;
  }
  .releases {
    margin-top: 0.6rem;
    padding-top: 0.4rem;
    border-top: 1px solid var(--border);
  }
  .find {
    margin-top: 0.6rem;
  }
  progress {
    width: 100%;
    height: 6px;
    accent-color: var(--accent);
    color-scheme: dark; /* sin esto el fondo de la barra es blanco */
  }
</style>
