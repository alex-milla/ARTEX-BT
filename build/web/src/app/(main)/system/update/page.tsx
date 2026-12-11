"use client";

import * as React from "react";

import {
  CheckCircle2Icon,
  DownloadIcon,
  RefreshCwIcon,
  RotateCcwIcon,
  SaveIcon,
  ShieldAlertIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import { formatBytes } from "@/lib/format";
import type { StorageStatus, UpdateConfig, UpdateMode, UpdateStatus } from "@/lib/types";
import { cn } from "@/lib/utils";

function fmtTime(value: string): string {
  if (!value) return "—";
  const n = Date.parse(value);
  if (!Number.isFinite(n)) return value;
  return new Date(n).toLocaleString(intlLocale, {
    year: "2-digit",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

export default function SystemUpdatePage() {
  const [status, setStatus] = React.useState<UpdateStatus | null>(null);
  const [loaded, setLoaded] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [checking, setChecking] = React.useState(false);
  const [repo, setRepo] = React.useState("");
  const [branch, setBranch] = React.useState("main");
  const [mode, setMode] = React.useState<UpdateMode>("release");
  const [token, setToken] = React.useState("");
  const [storage, setStorage] = React.useState<StorageStatus | null>(null);
  const [storageBusy, setStorageBusy] = React.useState(false);
  const [logDays, setLogDays] = React.useState("7");
  const [logRows, setLogRows] = React.useState("200000");

  // GET /api/system/update/status now refreshes GitHub on its own when there is
  // no cached check (or with ?refresh=1), mirroring the M4-CMS reference where
  // every page load/refresh shows the real latest release.
  const apply = React.useCallback((s: UpdateStatus) => {
    setStatus(s);
    setRepo(s.config.repo);
    setBranch(s.config.branch || "main");
    setMode(s.config.mode || "release");
  }, []);

  const load = React.useCallback(
    (force = false) => {
      api
        .updateStatus(force)
        .then(apply)
        .catch((e: unknown) => toast.error(t("Failed to check for updates: {error}", { error: (e as Error).message })))
        .finally(() => setLoaded(true));
    },
    [apply],
  );

  const runCheck = React.useCallback(() => {
    setChecking(true);
    api
      .updateCheck()
      .then(apply)
      .catch((e: unknown) => toast.error(t("Failed to check for updates: {error}", { error: (e as Error).message })))
      .finally(() => setChecking(false));
  }, [apply]);

  React.useEffect(() => {
    load();
  }, [load]);

  const applyStorage = React.useCallback((s: StorageStatus) => {
    setStorage(s);
    setLogDays(String(s.settings.server_logs_retention_days));
    setLogRows(String(s.settings.server_logs_max_rows));
  }, []);

  const loadStorage = React.useCallback(() => {
    api
      .storageStatus()
      .then(applyStorage)
      .catch((e: unknown) => toast.error(t("Failed to read storage: {error}", { error: (e as Error).message })));
  }, [applyStorage]);

  React.useEffect(() => {
    loadStorage();
  }, [loadStorage]);

  const saveStorageConfig = () => {
    setStorageBusy(true);
    api
      .storageConfig({
        server_logs_retention_days: Number(logDays) || 0,
        server_logs_max_rows: Number(logRows) || 0,
      })
      .then((s) => {
        applyStorage(s);
        toast.success(t("Storage settings saved"));
      })
      .catch((e: unknown) =>
        toast.error(t("Failed to save storage settings: {error}", { error: (e as Error).message })),
      )
      .finally(() => setStorageBusy(false));
  };

  const cleanup = (action: string, opts: { keep?: number; all?: boolean } = {}, confirmMsg?: string) => {
    if (confirmMsg && !window.confirm(confirmMsg)) return;
    setStorageBusy(true);
    api
      .storageCleanup(action, opts)
      .then((r) => {
        setStorage(r.status);
        const freed = Math.max(0, r.result.before_bytes - r.result.after_bytes);
        toast.success(t("Cleanup done: {freed} freed", { freed: formatBytes(freed) }));
        if (r.result.message) toast.warning(r.result.message);
      })
      .catch((e: unknown) => toast.error(t("Failed to clean up: {error}", { error: (e as Error).message })))
      .finally(() => setStorageBusy(false));
  };

  // While a job runs, poll the status endpoint for progress.
  React.useEffect(() => {
    if (status?.job.state !== "running") return;
    const timer = setInterval(() => {
      api
        .updateStatus()
        .then(setStatus)
        .catch(() => undefined);
    }, 1500);
    return () => clearInterval(timer);
  }, [status?.job.state]);

  // After the binary is swapped the backend restarts itself. The install request
  // answers only once the job is done (state "completed", restart_required true),
  // so waiting for a "running" state would never reload anything: wait for
  // /api/health to report the new version instead, then reload the page. The grace
  // period covers a reinstall of the same version, whose health answer matches
  // before the process has actually been replaced.
  const restartSince = React.useRef(0);
  React.useEffect(() => {
    if (!status?.restart_required) {
      restartSince.current = 0;
      return;
    }
    if (!restartSince.current) restartSince.current = Date.now();
    const want = (status.latest_version || status.current_version || "").replace(/^v/, "");
    const timer = setInterval(() => {
      api
        .health()
        .then((h) => {
          const got = (h.version || "").replace(/^v/, "");
          const settled = restartSince.current > 0 && Date.now() - restartSince.current >= 6000;
          if (h.ok && want !== "" && got === want && settled) {
            clearInterval(timer);
            toast.success(t("Update completed; reloading…"));
            setTimeout(() => window.location.reload(), 1200);
          }
        })
        .catch(() => undefined);
    }, 1500);
    return () => clearInterval(timer);
  }, [status?.restart_required, status?.latest_version, status?.current_version]);

  const saveConfig = (clearToken = false) => {
    let tokenPatch: Partial<UpdateConfig> = {};
    if (clearToken) tokenPatch = { token: "" };
    else if (token) tokenPatch = { token };
    setBusy(true);
    api
      .updateConfig({
        repo: repo.trim(),
        branch: branch.trim(),
        mode,
        ...tokenPatch,
      })
      .then((s) => {
        setStatus(s);
        setToken("");
        toast.success(t("Update configuration saved"));
        runCheck();
      })
      .catch((e: unknown) =>
        toast.error(t("Failed to save update configuration: {error}", { error: (e as Error).message })),
      )
      .finally(() => setBusy(false));
  };

  const check = () => runCheck();

  const install = (force: boolean) => {
    if (force && !window.confirm(t("Confirm forcing a reinstall?"))) return;
    setBusy(true);
    api
      .updateInstall(force)
      .then((s) => {
        setStatus(s);
        toast.success(t("Updated version: {version}", { version: s.latest_version }));
      })
      .catch((e: unknown) => toast.error(t("Failed to start update: {error}", { error: (e as Error).message })))
      .finally(() => setBusy(false));
  };

  const restore = (name: string) => {
    if (!window.confirm(t('Confirm restoring backup "{name}"?', { name }))) return;
    setBusy(true);
    api
      .updateRestore(name)
      .then((s) => {
        setStatus(s);
        toast.success(t("Restore completed"));
      })
      .catch((e: unknown) => toast.error(t("Restore failed: {error}", { error: (e as Error).message })))
      .finally(() => setBusy(false));
  };

  const running = status?.job.state === "running";

  const bytesRow = (label: string, value: number) => (
    <div className="flex justify-between gap-4">
      <span className="text-muted-foreground">{label}</span>
      <span className="font-mono text-xs">{formatBytes(value)}</span>
    </div>
  );

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t("System Update")}</h1>
          <p className="text-muted-foreground text-sm">
            {t("GitHub Release binary")} · {t("Source branch build")}
          </p>
        </div>
        <Button variant="outline" size="sm" onClick={() => load(true)} disabled={busy || checking}>
          <RefreshCwIcon /> {t("Refresh")}
        </Button>
      </div>

      <Card>
        <CardHeader>
          <CardTitle className="flex items-center gap-2 text-base">
            <ShieldAlertIcon className="size-4" /> {t("Repository")}
          </CardTitle>
          <CardDescription>{t("Update mode")}</CardDescription>
        </CardHeader>
        <CardContent className="grid gap-3 md:grid-cols-2">
          <div className="space-y-1">
            <Label>{t("Repository")}</Label>
            <Input
              value={repo}
              onChange={(e) => setRepo(e.target.value)}
              placeholder="owner/repo"
              disabled={!loaded || busy}
            />
          </div>
          <div className="space-y-1">
            <Label>{t("Branch")}</Label>
            <Input value={branch} onChange={(e) => setBranch(e.target.value)} disabled={!loaded || busy} />
          </div>
          <div className="space-y-1">
            <Label>{t("Update mode")}</Label>
            <Select value={mode} onValueChange={(v) => setMode(v as UpdateMode)}>
              <SelectTrigger>
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value="release">{t("GitHub Release binary")}</SelectItem>
                <SelectItem value="branch">{t("Source branch build")}</SelectItem>
              </SelectContent>
            </Select>
          </div>
          <div className="space-y-1">
            <Label>{t("Optional GitHub token")}</Label>
            <div className="flex items-center gap-2">
              <Input
                type="password"
                value={token}
                onChange={(e) => setToken(e.target.value)}
                placeholder={status?.token_configured ? t("Configured (leave empty to keep)") : t("Optional")}
                disabled={!loaded || busy}
              />
              <Button
                variant="outline"
                size="sm"
                onClick={() => saveConfig(true)}
                disabled={!loaded || busy || !status?.token_configured}
              >
                {t("Clear token")}
              </Button>
            </div>
          </div>
          <div className="md:col-span-2 flex justify-end">
            <Button onClick={() => saveConfig()} disabled={!loaded || busy || !repo.trim()}>
              <SaveIcon /> {t("Save")}
            </Button>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="flex-row flex-wrap items-center justify-between gap-3">
          <CardTitle className="flex items-center gap-2 text-base">
            <DownloadIcon className="size-4" /> {t("Version")}
          </CardTitle>
          <div className="flex flex-wrap gap-2">
            <Button variant="outline" size="sm" onClick={check} disabled={!loaded || busy || checking || running}>
              {checking ? (
                t("Loading…")
              ) : (
                <>
                  <RefreshCwIcon /> {t("Check for updates")}
                </>
              )}
            </Button>
            <Button
              size="sm"
              onClick={() => install(false)}
              disabled={!loaded || busy || running || !status?.update_available}
            >
              <DownloadIcon /> {t("Install Update")}
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={() => install(true)}
              disabled={!loaded || busy || running || !status?.config.repo}
            >
              {t("Force Reinstall")}
            </Button>
          </div>
        </CardHeader>
        <CardContent className="flex flex-col gap-2 text-sm">
          <div className="flex justify-between gap-4">
            <span className="text-muted-foreground">{t("Installed version")}</span>
            <span className="font-mono">{status?.current_version || "—"}</span>
          </div>
          <div className="flex justify-between gap-4">
            <span className="text-muted-foreground">{t("Latest version on GitHub")}</span>
            <span className="font-mono">{status?.latest_version || "—"}</span>
          </div>
          {status?.asset && (
            <div className="flex justify-between gap-4">
              <span className="text-muted-foreground">{t("Asset")}</span>
              <span className="truncate font-mono text-xs">{status.asset}</span>
            </div>
          )}
          {status?.published_at && (
            <div className="flex justify-between gap-4">
              <span className="text-muted-foreground">{t("Published")}</span>
              <span>{fmtTime(status.published_at)}</span>
            </div>
          )}
          {status?.update_available && (
            <p className="flex items-center gap-2 text-emerald-600 dark:text-emerald-400">
              <CheckCircle2Icon className="size-4" /> {t("Update available")}
            </p>
          )}
          {loaded && status && !status.update_available && !status.latest_version && (
            <p className="text-muted-foreground text-xs">{t("No release found on GitHub yet")}</p>
          )}
          {status?.restart_required && (
            <p className="text-amber-600 dark:text-amber-400">
              {t("Restart required")} · {t("Waiting for the server to restart…")}
            </p>
          )}
          {status?.release_notes && (
            <details className="rounded-md border p-2">
              <summary className="cursor-pointer text-sm font-medium">{t("Release notes")}</summary>
              <pre className="mt-2 max-h-48 overflow-auto whitespace-pre-wrap font-mono text-xs">
                {status.release_notes}
              </pre>
            </details>
          )}
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-base">{t("Update progress")}</CardTitle>
          <CardDescription>
            {t("Step")}: {status?.job.step || "—"} · {t("State")}: {status?.job.state || "idle"}
          </CardDescription>
        </CardHeader>
        <CardContent>
          {running && (
            <p className="mb-2 text-sm text-amber-600 dark:text-amber-400">{t("Update running — please wait")}</p>
          )}
          {status?.job.error && <p className="mb-2 text-sm text-destructive">{status.job.error}</p>}
          <pre
            className={cn(
              "max-h-72 overflow-auto rounded-md bg-muted/70 p-3 font-mono text-xs leading-relaxed",
              !status?.job.logs?.length && "text-muted-foreground",
            )}
          >
            {status?.job.logs?.length ? status.job.logs.join("\n") : "—"}
          </pre>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle className="text-base">{t("Backups")}</CardTitle>
          <CardDescription>{t("Restore")}</CardDescription>
        </CardHeader>
        <CardContent className="p-0">
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t("Version")}</TableHead>
                <TableHead>{t("Created")}</TableHead>
                <TableHead className="w-24 text-right">{t("Actions")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {!status?.backups?.length && (
                <TableRow>
                  <TableCell colSpan={3} className="text-muted-foreground py-8 text-center text-sm">
                    {t("No backups yet")}
                  </TableCell>
                </TableRow>
              )}
              {status?.backups?.map((b) => (
                <TableRow key={b.name}>
                  <TableCell className="font-mono text-xs">
                    {b.version || "—"}
                    {!b.has_binary && <span className="text-muted-foreground"> · —</span>}
                  </TableCell>
                  <TableCell className="text-muted-foreground font-mono text-xs">{fmtTime(b.created_at)}</TableCell>
                  <TableCell className="text-right">
                    <Button variant="outline" size="sm" onClick={() => restore(b.name)} disabled={busy || running}>
                      <RotateCcwIcon /> {t("Restore")}
                    </Button>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      <Card>
        <CardHeader className="flex-row flex-wrap items-center justify-between gap-3">
          <div>
            <CardTitle className="flex items-center gap-2 text-base">
              <Trash2Icon className="size-4" /> {t("Disk & Storage")}
            </CardTitle>
            <CardDescription>{t("Space used by the install, the database and the data directory")}</CardDescription>
          </div>
          <Button variant="outline" size="sm" onClick={loadStorage} disabled={storageBusy}>
            <RefreshCwIcon /> {t("Refresh")}
          </Button>
        </CardHeader>
        <CardContent className="flex flex-col gap-4 text-sm">
          {!storage && <p className="text-muted-foreground">{t("Loading…")}</p>}
          {storage && (
            <>
              <div className="flex flex-col gap-1">
                <div className="flex flex-wrap justify-between gap-2">
                  <span className="font-medium">
                    {t("{used} used of {total} ({pct}%)", {
                      used: formatBytes(storage.disk.used_bytes),
                      total: formatBytes(storage.disk.total_bytes),
                      pct: storage.disk.used_percent.toFixed(1),
                    })}
                  </span>
                  <span className="text-muted-foreground">
                    {t("Free space")}: {formatBytes(storage.disk.free_bytes)}
                  </span>
                </div>
                <div className="h-2 w-full overflow-hidden rounded-full bg-muted">
                  <div
                    className={cn(
                      "h-full",
                      storage.disk.used_percent >= 90
                        ? "bg-destructive"
                        : storage.disk.used_percent >= 80
                          ? "bg-amber-500"
                          : "bg-emerald-500",
                    )}
                    style={{ width: `${Math.min(100, storage.disk.used_percent)}%` }}
                  />
                </div>
                <span className="text-muted-foreground font-mono text-xs">{storage.disk.path}</span>
                {storage.partial && (
                  <span className="text-amber-600 text-xs dark:text-amber-400">
                    {t("Disk read is partial: some sizes are a lower bound.")}
                  </span>
                )}
              </div>

              <div className="grid gap-x-6 gap-y-1 md:grid-cols-2">
                <div className="flex flex-col gap-1">
                  <span className="font-medium">{t("Database")}</span>
                  {bytesRow(t("Database size"), storage.database.size_bytes)}
                  {bytesRow(t("Server logs"), storage.database.server_logs_bytes)}
                  <span className="text-muted-foreground text-xs">
                    {t("Server logs rows")}: {storage.database.server_logs_rows.toLocaleString(intlLocale)}
                  </span>
                </div>
                <div className="flex flex-col gap-1">
                  <span className="font-medium">{t("Files")}</span>
                  {bytesRow(t("Update backups"), storage.update.backups_bytes)}
                  {bytesRow(t("Update temp"), storage.update.temp_bytes)}
                  {bytesRow(t("Traffic captures"), storage.data.traffic_bytes)}
                  {bytesRow(t("Task files"), storage.data.tasks_bytes)}
                  {bytesRow(t("Session files"), storage.data.sessions_bytes)}
                  {bytesRow(t("Task archives"), storage.data.archives_bytes)}
                  {bytesRow(t("Evidence"), storage.data.evidence_bytes)}
                  {bytesRow(t("PostgreSQL logs"), storage.system.postgres_logs_bytes)}
                  {bytesRow(t("System journal"), storage.system.journal_bytes)}
                </div>
              </div>

              <div className="grid gap-3 rounded-lg border p-3 md:grid-cols-[1fr_1fr_auto]">
                <div className="space-y-1">
                  <Label>{t("Server log retention (days)")}</Label>
                  <Input value={logDays} onChange={(e) => setLogDays(e.target.value)} inputMode="numeric" />
                </div>
                <div className="space-y-1">
                  <Label>{t("Server log max rows")}</Label>
                  <Input value={logRows} onChange={(e) => setLogRows(e.target.value)} inputMode="numeric" />
                </div>
                <div className="flex items-end">
                  <Button onClick={saveStorageConfig} disabled={storageBusy}>
                    <SaveIcon /> {t("Save")}
                  </Button>
                </div>
                <p className="text-muted-foreground text-xs md:col-span-3">{t("0 = no limit")}</p>
              </div>

              <div className="flex flex-wrap gap-2">
                <Button
                  variant="outline"
                  size="sm"
                  disabled={storageBusy}
                  onClick={() => cleanup("server_logs", {}, t("Confirm pruning the server logs to the saved limits?"))}
                >
                  <Trash2Icon /> {t("Prune server logs")}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={storageBusy}
                  onClick={() =>
                    cleanup("update_backups", { keep: 1 }, t("Confirm keeping only the newest update backup?"))
                  }
                >
                  <Trash2Icon /> {t("Keep latest backup only")}
                </Button>
                <Button variant="outline" size="sm" disabled={storageBusy} onClick={() => cleanup("update_tmp")}>
                  <Trash2Icon /> {t("Clear update temp")}
                </Button>
                <Button
                  variant="outline"
                  size="sm"
                  disabled={storageBusy}
                  onClick={() =>
                    cleanup("traffic", {}, t("Confirm deleting captured traffic older than the retention window?"))
                  }
                >
                  <Trash2Icon /> {t("Prune captured traffic")}
                </Button>
              </div>
            </>
          )}
        </CardContent>
      </Card>
    </div>
  );
}
