// Typed access to the Go bindings (generated into ../../wailsjs) and the scan
// events. The DTO types are the generated ones; scan event payloads are not
// referenced by a binding directly, but they reach the generated models through Meta.
import {
  AddManualRecord,
  AdminKeys,
  Breakdown,
  Budgets,
  CheckForUpdates,
  Compare,
  DeleteAdminKey,
  DeleteBudget,
  DeleteLimit,
  DeleteManualRecord,
  ExportData,
  ImportCSV,
  ImportJSON,
  InstallUpdate,
  LimitSettings,
  Limits,
  ManualRecords,
  Meta,
  OpenReleasePage,
  PickSourcePath,
  Prices,
  Rescan,
  ResetPriceOverride,
  ResetSourcePath,
  RestartToUpdate,
  SaveBudget,
  SaveLimit,
  Sessions,
  SetAdminKey,
  SetPriceOverride,
  SetSourceEnabled,
  SetUpdateSettings,
  SetWeeklyStart,
  SkipUpdate,
  SourceSettings,
  Summary,
  TimeSeries,
  UpdateManualRecord,
  UpdateSettings,
  UpdateStatus,
} from '../../wailsjs/go/main/App'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import type { app } from '../../wailsjs/go/models'

export type Filter = app.FilterDTO
export type Totals = app.TotalsDTO
export type SummaryData = app.SummaryDTO
export type TimeSeriesData = app.TimeSeriesDTO
export type BreakdownData = app.BreakdownDTO
export type BreakdownRow = app.BreakdownRowDTO
export type CompareData = app.CompareDTO
export type CompareRow = app.CompareRowDTO
export type LimitsData = app.LimitsDTO
export type LimitItem = app.LimitDTO
export type CurrentWindow = app.CurrentWindowDTO
export type MetaData = app.MetaDTO
export type SourceInfo = app.SourceDTO

export type SourceSetting = app.SourceSettingDTO
export type AdminKeysData = app.AdminKeysDTO
export type AdminKeyState = app.AdminKeyDTO
export type PricesData = app.PricesDTO
export type PriceRow = app.PriceRowDTO
export type PriceSet = app.PriceSetDTO
export type PriceOverride = app.PriceOverrideDTO
export type LimitSettingsData = app.LimitSettingsDTO
export type LimitSetting = app.LimitSettingDTO
export type WeeklyStart = app.WeeklyStartDTO
export type Budget = app.BudgetDTO
export type ManualRecord = app.ManualRecordDTO
export type ManualList = app.ManualListDTO
export type ImportResult = app.ImportResultDTO
export type ExportResult = app.ExportResultDTO

export type UpdateStatusData = app.UpdateStatusDTO
export type UpdateSettingsData = app.UpdateSettingsDTO

/** UpdateStatusData.state values (see internal/app/dto.go). */
export type UpdateState =
  | 'idle'
  | 'checking'
  | 'up_to_date'
  | 'available'
  | 'downloading'
  | 'installed'
  | 'error'
  | 'dev_build'
/** UpdateSettingsData.mode values. */
export type UpdateMode = 'off' | 'ask' | 'auto'
/** UpdateStatusData.notInstallable values; '' when the update can be installed in place. */
export type UpdateNotInstallable = '' | 'not_writable' | 'managed' | 'unsupported'

export type ScanStep = app.ScanStep
export type ScanSummary = app.ScanSummaryDTO

export type Dimension = 'service' | 'model' | 'project' | 'session' | 'source'
export type Bucket = 'hour' | 'day' | 'week' | 'month'
export type StackBy = '' | 'service' | 'model' | 'source'

export const api = {
  summary: (f: Filter) => Summary(f),
  timeSeries: (f: Filter, bucket: Bucket, stackBy: StackBy) => TimeSeries(f, bucket, stackBy),
  breakdown: (f: Filter, dim: Dimension) => Breakdown(f, dim),
  compare: (f: Filter) => Compare(f),
  sessions: (f: Filter, limit: number) => Sessions(f, limit),
  limits: () => Limits(),
  meta: () => Meta(),
  /** Starts a scan and returns its id (or the id of the scan already running). */
  rescan: () => Rescan(),

  // Settings. No binding takes a file path: folders and files are chosen in
  // native dialogs opened by the backend.
  sourceSettings: () => SourceSettings(),
  setSourceEnabled: (id: string, enabled: boolean) => SetSourceEnabled(id, enabled),
  /** Opens a folder dialog; resolves true when the user closed it without choosing. */
  pickSourcePath: (id: string) => PickSourcePath(id),
  resetSourcePath: (id: string) => ResetSourcePath(id),
  adminKeys: () => AdminKeys(),
  /** The key goes in and is never returned; the answer holds the masked state only. */
  setAdminKey: (provider: string, key: string) => SetAdminKey(provider, key),
  deleteAdminKey: (provider: string) => DeleteAdminKey(provider),
  prices: () => Prices(),
  setPriceOverride: (o: PriceOverride) => SetPriceOverride(o),
  resetPriceOverride: (model: string) => ResetPriceOverride(model),
  limitSettings: () => LimitSettings(),
  saveLimit: (l: LimitSetting) => SaveLimit(l),
  deleteLimit: (id: number) => DeleteLimit(id),
  setWeeklyStart: (w: WeeklyStart) => SetWeeklyStart(w),
  budgets: () => Budgets(),
  saveBudget: (b: Budget) => SaveBudget(b),
  deleteBudget: (id: number) => DeleteBudget(id),

  // Data.
  manualRecords: () => ManualRecords(),
  addManualRecord: (r: ManualRecord) => AddManualRecord(r),
  updateManualRecord: (r: ManualRecord) => UpdateManualRecord(r),
  deleteManualRecord: (id: string) => DeleteManualRecord(id),
  /** Opens a file dialog; the result has `canceled` set when it was closed. */
  importCsv: () => ImportCSV(),
  importJson: () => ImportJSON(),
  exportData: (format: 'csv' | 'json', f: Filter) => ExportData(format, f),

  // Updates. Install and restart answer at once; the progress arrives as
  // update:status events.
  updateStatus: () => UpdateStatus(),
  updateSettings: () => UpdateSettings(),
  setUpdateSettings: (s: UpdateSettingsData) => SetUpdateSettings(s),
  /** The user's explicit check; it runs in every mode, "off" included. */
  checkForUpdates: () => CheckForUpdates(),
  installUpdate: () => InstallUpdate(),
  skipUpdate: (version: string) => SkipUpdate(version),
  restartToUpdate: () => RestartToUpdate(),
  /** Opens the release page of the available or installed release in the browser. */
  openReleasePage: () => OpenReleasePage(),
}

/** Subscribes to scan progress; returns the unsubscribe function. */
export function onScanProgress(cb: (step: ScanStep) => void): () => void {
  return EventsOn('scan:progress', (step: ScanStep) => cb(step))
}

/** Subscribes to the end of a scan; returns the unsubscribe function. */
export function onScanDone(cb: (sum: ScanSummary) => void): () => void {
  return EventsOn('scan:done', (sum: ScanSummary) => cb(sum))
}

/** Subscribes to updater state changes; returns the unsubscribe function. */
export function onUpdateStatus(cb: (st: UpdateStatusData) => void): () => void {
  return EventsOn('update:status', (st: UpdateStatusData) => cb(st))
}

/** Subscribes to the tray's "open the update settings" request; returns the unsubscribe function. */
export function onUpdateOpenSettings(cb: () => void): () => void {
  return EventsOn('update:open-settings', () => cb())
}

export function errorMessage(e: unknown): string {
  if (typeof e === 'string') return e
  if (e instanceof Error) return e.message
  return 'Bilinmeyen hata'
}
