"use client";

import * as React from "react";

import { CheckCircle2Icon, DownloadIcon, RefreshCwIcon, RotateCcwIcon, SaveIcon, ShieldAlertIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import type { UpdateConfig, UpdateMode, UpdateStatus } from "@/lib/types";
import { cn } from "@/lib/utils";

const UPDATE_AUTO_CHECK_KEY = "artex.update.lastCheck";
const UPDATE_AUTO_CHECK_TTL = 10 * 60 * 1000; // 10 minutes; manual check always forces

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

  const load = React.useCallback(() => {
    api
      .updateStatus()
      .then((s) => {
        setStatus(s);
        setRepo(s.config.repo);
        setBranch(s.config.branch || "main");
        setMode(s.config.mode || "release");
      })
      .catch((e: unknown) => toast.error(t("Failed to load reports: {error}", { error: (e as Error).message })))
      .finally(() => setLoaded(true));
  }, []);

  // Auto-check GitHub once shortly after opening the page. The timestamp keeps
  // repeated visits inside the TTL from hitting the GitHub API every time; the
  // Check button and a config save always force a fresh check.
  const runCheck = React.useCallback((force: boolean) => {
    if (!force) {
      let last = 0;
      try {
        last = Number(window.localStorage.getItem(UPDATE_AUTO_CHECK_KEY) ?? 0);
      } catch {
        // storage blocked: fall through and check
      }
      if (Date.now() - last < UPDATE_AUTO_CHECK_TTL) return;
    }
    setChecking(true);
    api
      .updateCheck()
      .then((s) => {
        setStatus(s);
        try {
          window.localStorage.setItem(UPDATE_AUTO_CHECK_KEY, String(Date.now()));
        } catch {
          // storage blocked: the check still succeeded in memory
        }
      })
      .catch((e: unknown) => toast.error(t("Failed to check for updates: {error}", { error: (e as Error).message })))
      .finally(() => setChecking(false));
  }, []);

  React.useEffect(() => {
    load();
  }, [load]);

  React.useEffect(() => {
    if (!loaded) return;
    runCheck(false);
  }, [loaded, runCheck]);

  // While a job runs, poll the status endpoint. Once the binary has been swapped
  // and the service restarts, wait for /api/health to answer with the new
  // version and reload the page automatically.
  React.useEffect(() => {
    if (status?.job.state !== "running") return;
    const timer = setInterval(() => {
      api
        .updateStatus()
        .then((s) => {
          setStatus(s);
          if (s.job.state === "completed" && s.restart_required) {
            api
              .health()
              .then((h) => {
                if (h.ok && (h.version === s.latest_version || h.version === s.current_version)) {
                  clearInterval(timer);
                  toast.success(t("Update completed; reloading…"));
                  setTimeout(() => window.location.reload(), 1200);
                }
              })
              .catch(() => undefined);
          }
        })
        .catch(() => undefined);
    }, 1500);
    return () => clearInterval(timer);
  }, [status]);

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
        runCheck(true);
      })
      .catch((e: unknown) =>
        toast.error(t("Failed to save update configuration: {error}", { error: (e as Error).message })),
      )
      .finally(() => setBusy(false));
  };

  const check = () => runCheck(true);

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

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-xl font-semibold tracking-tight">{t("System Update")}</h1>
          <p className="text-muted-foreground text-sm">
            {t("GitHub Release binary")} · {t("Source branch build")}
          </p>
        </div>
        <Button variant="outline" size="sm" onClick={load} disabled={busy}>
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
            <p className="text-muted-foreground text-xs">{t("No updates available")}</p>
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
    </div>
  );
}
