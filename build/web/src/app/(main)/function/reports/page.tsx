"use client";

import * as React from "react";

import {
  CheckIcon,
  CopyIcon,
  DownloadIcon,
  FileTextIcon,
  PencilIcon,
  PrinterIcon,
  RefreshCwIcon,
  SearchIcon,
  Trash2Icon,
} from "lucide-react";
import { toast } from "sonner";

import { Markdown } from "@/components/markdown";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";

import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";
import { Textarea } from "@/components/ui/textarea";
import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import type { ImportableReportFile, Report, ReportItem } from "@/lib/types";
import { cn, copyText } from "@/lib/utils";

const KIND_OPTIONS = [
  { value: "all", label: t("All") },
  { value: "executive", label: t("Executive") },
  { value: "technical", label: t("Technical") },
  { value: "remediation", label: t("Remediation") },
  { value: "general", label: t("General") },
];

type Draft = { title: string; kind: string; target: string; summary: string; content: string };

function fmtTime(iso: string): string {
  const n = Date.parse(iso);
  if (!Number.isFinite(n)) return iso;
  return new Date(n).toLocaleString(intlLocale, {
    year: "2-digit",
    month: "2-digit",
    day: "2-digit",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function kindClass(kind: string): string {
  switch (kind) {
    case "executive":
      return "bg-amber-500/15 text-amber-700 dark:text-amber-300";
    case "technical":
      return "bg-sky-500/15 text-sky-700 dark:text-sky-300";
    case "remediation":
      return "bg-emerald-500/15 text-emerald-700 dark:text-emerald-300";
    default:
      return "bg-muted text-muted-foreground";
  }
}

export default function ReportsPage() {
  const [reports, setReports] = React.useState<ReportItem[]>([]);
  const [total, setTotal] = React.useState(0);
  const [kind, setKind] = React.useState("all");
  const [query, setQuery] = React.useState("");
  const [search, setSearch] = React.useState("");
  const [loading, setLoading] = React.useState(true);
  const [detail, setDetail] = React.useState<Report | null>(null);
  const [draft, setDraft] = React.useState<Draft | null>(null);
  const [editing, setEditing] = React.useState(false);
  const [raw, setRaw] = React.useState(false);
  const [copied, setCopied] = React.useState(false);
  const [importOpen, setImportOpen] = React.useState(false);
  const [importPath, setImportPath] = React.useState("");
  const [importTitle, setImportTitle] = React.useState("");
  const [importKind, setImportKind] = React.useState("auto");
  const [importFiles, setImportFiles] = React.useState<ImportableReportFile[]>([]);
  const [loadingFiles, setLoadingFiles] = React.useState(false);
  const [busy, setBusy] = React.useState(false);

  const load = React.useCallback((k: string, q: string) => {
    setLoading(true);
    api
      .reports({ kind: k, q, limit: 100 })
      .then((r) => {
        setReports(r.reports);
        setTotal(r.total);
      })
      .catch((e: unknown) => toast.error(t("Failed to load reports: {error}", { error: (e as Error).message })))
      .finally(() => setLoading(false));
  }, []);

  React.useEffect(() => {
    load(kind, search);
  }, [kind, search, load]);

  React.useEffect(() => {
    if (!importOpen) return;
    setLoadingFiles(true);
    api
      .importableReports()
      .then((r) => setImportFiles(r.files))
      .catch((e: unknown) => toast.error(t("Failed to load reports: {error}", { error: (e as Error).message })))
      .finally(() => setLoadingFiles(false));
  }, [importOpen]);

  const applyDetail = React.useCallback((r: Report) => {
    setDetail(r);
    setDraft({ title: r.title, kind: r.kind, target: r.target, summary: r.summary, content: r.content });
    setEditing(false);
    setRaw(false);
  }, []);

  const open = (id: number) => {
    api
      .reportDoc(id)
      .then(applyDetail)
      .catch((e: unknown) => toast.error(t("Failed to open report: {error}", { error: (e as Error).message })));
  };

  const save = () => {
    if (!detail || !draft) return;
    setBusy(true);
    api
      .updateReportDoc(detail.id, draft)
      .then(() => {
        toast.success(t("Saved"));
        return api.reportDoc(detail.id);
      })
      .then(applyDetail)
      .then(() => load(kind, search))
      .catch((e: unknown) => toast.error(t("Save failed: {error}", { error: (e as Error).message })))
      .finally(() => setBusy(false));
  };

  const remove = (r: ReportItem) => {
    if (!window.confirm(t('Confirm deleting report "{name}"?', { name: r.title }))) return;
    api
      .deleteReportDoc(r.id)
      .then(() => {
        toast.success(t("Report deleted"));
        if (detail?.id === r.id) setDetail(null);
        load(kind, search);
      })
      .catch((e: unknown) => toast.error(t("Delete failed: {error}", { error: (e as Error).message })));
  };

  const copy = async () => {
    if (!detail) return;
    if (await copyText(detail.content)) {
      setCopied(true);
      toast.success(t("Markdown copied"));
      setTimeout(() => setCopied(false), 1500);
    } else {
      toast.error(t("Copy failed; please select the text and copy it manually"));
    }
  };

  const doImport = () => {
    const path = importPath.trim();
    if (!path) return;
    setBusy(true);
    api
      .importWorkspaceReport({
        path,
        title: importTitle.trim() || undefined,
        kind: importKind === "auto" ? undefined : importKind,
      })
      .then((r) => {
        toast.success(t("Report created"));
        setImportOpen(false);
        setImportPath("");
        setImportTitle("");
        setImportKind("auto");
        load(kind, search);
        open(r.id);
      })
      .catch((e: unknown) => toast.error(t("Failed to import report: {error}", { error: (e as Error).message })))
      .finally(() => setBusy(false));
  };

  let viewLabel = t("Report preview");
  if (editing) viewLabel = t("Report editor");
  else if (raw) viewLabel = t("Raw Markdown");

  return (
    <div className="flex flex-col gap-4">
      <Card>
        <CardHeader className="flex-row flex-wrap items-center justify-between gap-3">
          <CardTitle className="flex items-center gap-2 text-sm">
            <FileTextIcon className="size-4" /> {t("Reports")}
            <span className="text-muted-foreground font-normal">({total})</span>
          </CardTitle>
          <div className="flex items-center gap-2">
            <Button variant="outline" size="sm" onClick={() => setImportOpen(true)}>
              <DownloadIcon className="rotate-180" /> {t("Import from Workspace")}
            </Button>
            <Button
              variant="ghost"
              size="icon"
              className="size-8"
              title={t("Refresh")}
              onClick={() => load(kind, search)}
            >
              <RefreshCwIcon className={cn("size-4", loading && "animate-spin")} />
            </Button>
          </div>
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          <div className="flex flex-wrap items-center gap-2">
            <div className="relative w-full max-w-xs">
              <SearchIcon className="text-muted-foreground pointer-events-none absolute top-1/2 left-2 size-4 -translate-y-1/2" />
              <Input
                value={query}
                onChange={(e) => setQuery(e.target.value)}
                onKeyDown={(e) => e.key === "Enter" && setSearch(query)}
                placeholder={t("Search reports")}
                className="pl-8"
              />
            </div>
            <Select value={kind} onValueChange={setKind}>
              <SelectTrigger className="w-40">
                <SelectValue placeholder={t("Report type")} />
              </SelectTrigger>
              <SelectContent>
                {KIND_OPTIONS.map((o) => (
                  <SelectItem key={o.value} value={o.value}>
                    {o.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
            <Button variant="secondary" size="sm" onClick={() => setSearch(query)}>
              {t("Search")}
            </Button>
          </div>

          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t("Title")}</TableHead>
                <TableHead className="w-32">{t("Kind")}</TableHead>
                <TableHead className="w-48">{t("Target")}</TableHead>
                <TableHead className="w-40">{t("Created")}</TableHead>
                <TableHead className="w-24 text-right">{t("Actions")}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {reports.length === 0 && (
                <TableRow>
                  <TableCell colSpan={5} className="text-muted-foreground py-10 text-center text-sm">
                    {loading ? t("Loading…") : t("No reports yet")}
                  </TableCell>
                </TableRow>
              )}
              {reports.map((r) => (
                <TableRow key={r.id}>
                  <TableCell>
                    <button
                      type="button"
                      onClick={() => open(r.id)}
                      className="flex max-w-md items-center gap-2 text-left hover:underline"
                    >
                      <FileTextIcon className="size-4 shrink-0 text-blue-500" />
                      <span className="truncate font-medium">{r.title}</span>
                    </button>
                    {r.summary && <div className="text-muted-foreground truncate text-xs">{r.summary}</div>}
                  </TableCell>
                  <TableCell>
                    <span className={cn("rounded px-2 py-0.5 text-xs", kindClass(r.kind))}>
                      {KIND_OPTIONS.find((o) => o.value === r.kind)?.label ?? r.kind}
                    </span>
                  </TableCell>
                  <TableCell className="text-muted-foreground truncate text-xs">{r.target || "—"}</TableCell>
                  <TableCell className="text-muted-foreground text-xs">{fmtTime(r.created_at)}</TableCell>
                  <TableCell>
                    <div className="flex items-center justify-end gap-1">
                      <Button
                        variant="ghost"
                        size="icon"
                        className="size-7"
                        title={t("Download")}
                        onClick={() =>
                          api
                            .downloadReportDoc(r.id, r.title)
                            .catch((e: unknown) =>
                              toast.error(t("Download failed: {error}", { error: (e as Error).message })),
                            )
                        }
                      >
                        <DownloadIcon className="size-3.5" />
                      </Button>
                      <Button
                        variant="ghost"
                        size="icon"
                        className="text-destructive size-7"
                        title={t("Delete")}
                        onClick={() => remove(r)}
                      >
                        <Trash2Icon className="size-3.5" />
                      </Button>
                    </div>
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </CardContent>
      </Card>

      <Dialog open={detail !== null} onOpenChange={(o) => !o && setDetail(null)}>
        <DialogContent className="flex h-[min(92dvh,960px)] w-[min(96vw,1200px)] max-w-none flex-col gap-0 overflow-hidden p-0 sm:max-w-none">
          {detail && (
            <>
              <DialogHeader className="border-b px-6 py-4 pr-12">
                <DialogTitle className="flex items-center gap-2 truncate font-mono text-sm">
                  <FileTextIcon className="size-4 shrink-0" />
                  <span className="truncate" title={detail.title}>
                    {detail.title}
                  </span>
                </DialogTitle>
                <div className="text-muted-foreground flex flex-wrap gap-3 text-xs">
                  <span>{fmtTime(detail.created_at)}</span>
                  {detail.target && <span>{detail.target}</span>}
                  {detail.source_path && <span>{detail.source_path}</span>}
                  {detail.conversation_id && <span>conv-{detail.conversation_id}</span>}
                </div>
              </DialogHeader>

              {editing && draft ? (
                <div className="min-h-0 flex-1 overflow-auto p-6">
                  <div className="mx-auto w-full max-w-4xl space-y-3">
                    <div className="grid gap-2 sm:grid-cols-2">
                      <div className="space-y-1">
                        <Label>{t("Title")}</Label>
                        <Input value={draft.title} onChange={(e) => setDraft({ ...draft, title: e.target.value })} />
                      </div>
                      <div className="space-y-1">
                        <Label>{t("Report type")}</Label>
                        <Select value={draft.kind} onValueChange={(v) => setDraft({ ...draft, kind: v })}>
                          <SelectTrigger>
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {KIND_OPTIONS.filter((o) => o.value !== "all").map((o) => (
                              <SelectItem key={o.value} value={o.value}>
                                {o.label}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                      </div>
                      <div className="space-y-1">
                        <Label>{t("Target")}</Label>
                        <Input value={draft.target} onChange={(e) => setDraft({ ...draft, target: e.target.value })} />
                      </div>
                      <div className="space-y-1">
                        <Label>{t("Summary")}</Label>
                        <Input
                          value={draft.summary}
                          onChange={(e) => setDraft({ ...draft, summary: e.target.value })}
                        />
                      </div>
                    </div>
                    <div className="space-y-1">
                      <Label>{t("Content")}</Label>
                      <Textarea
                        value={draft.content}
                        onChange={(e) => setDraft({ ...draft, content: e.target.value })}
                        spellCheck={false}
                        className="min-h-[55vh] resize-y font-mono text-xs leading-relaxed"
                      />
                    </div>
                  </div>
                </div>
              ) : (
                <div className="min-h-0 flex-1 overflow-auto p-6">
                  <div className="mx-auto w-full max-w-4xl">
                    {raw ? (
                      <pre className="rounded-md bg-muted/70 p-4 font-mono text-xs whitespace-pre-wrap">
                        {detail.content}
                      </pre>
                    ) : (
                      <div className="rounded-md border bg-muted/20 p-6">
                        <Markdown text={detail.content} />
                      </div>
                    )}
                  </div>
                </div>
              )}

              <div className="flex flex-row flex-wrap items-center justify-between gap-2 border-t px-6 py-3">
                <div className="text-muted-foreground text-xs">{viewLabel}</div>
                <div className="flex flex-wrap gap-2">
                  {!editing && (
                    <Button variant="outline" size="sm" onClick={() => setRaw(!raw)}>
                      {raw ? t("Preview") : t("Raw Markdown")}
                    </Button>
                  )}
                  <Button variant="outline" size="sm" onClick={copy}>
                    {copied ? <CheckIcon /> : <CopyIcon />} {t("Copy Markdown")}
                  </Button>
                  <Button
                    variant="outline"
                    size="sm"
                    onClick={() =>
                      api
                        .downloadReportDoc(detail.id, detail.title)
                        .catch((e: unknown) =>
                          toast.error(t("Download failed: {error}", { error: (e as Error).message })),
                        )
                    }
                  >
                    <DownloadIcon /> {t("Download")}
                  </Button>
                  <Button variant="outline" size="sm" onClick={() => window.print()}>
                    <PrinterIcon /> {t("Print")}
                  </Button>
                  {editing ? (
                    <>
                      <Button variant="ghost" size="sm" onClick={() => setEditing(false)} disabled={busy}>
                        {t("Cancel")}
                      </Button>
                      <Button size="sm" onClick={save} disabled={busy}>
                        {t("Save")}
                      </Button>
                    </>
                  ) : (
                    <Button size="sm" onClick={() => setEditing(true)}>
                      <PencilIcon /> {t("Edit")}
                    </Button>
                  )}
                </div>
              </div>
            </>
          )}
        </DialogContent>
      </Dialog>

      <Dialog open={importOpen} onOpenChange={setImportOpen}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{t("Import a Markdown report from the workspace")}</DialogTitle>
          </DialogHeader>
          <div className="space-y-3">
            <div className="space-y-1">
              <Label>{t("Found Markdown files")}</Label>
              <div className="max-h-40 overflow-auto rounded-md border">
                {loadingFiles ? (
                  <div className="text-muted-foreground p-3 text-xs">{t("Loading…")}</div>
                ) : importFiles.length === 0 ? (
                  <div className="text-muted-foreground p-3 text-xs">{t("No Markdown files found")}</div>
                ) : (
                  importFiles.map((f) => (
                    <button
                      key={f.path}
                      type="button"
                      onClick={() => setImportPath(f.path)}
                      className={cn(
                        "flex w-full items-center justify-between gap-2 px-2 py-1.5 text-left text-xs hover:bg-accent",
                        importPath === f.path && "bg-accent",
                      )}
                    >
                      <span className="truncate font-mono">{f.path}</span>
                      <span className="text-muted-foreground flex shrink-0 items-center gap-2">
                        {f.conversation_id ? `conv-${f.conversation_id}` : f.task_id ? `task-${f.task_id}` : ""}
                        {f.imported && <span className="text-emerald-600">{t("Imported")}</span>}
                      </span>
                    </button>
                  ))
                )}
              </div>
            </div>
            <div className="space-y-1">
              <Label>{t("Path")}</Label>
              <Input
                autoFocus
                value={importPath}
                onChange={(e) => setImportPath(e.target.value)}
                placeholder="sessions/conv-31/report.md"
              />
            </div>
            <div className="space-y-1">
              <Label>
                {t("Title")} ({t("Optional")})
              </Label>
              <Input value={importTitle} onChange={(e) => setImportTitle(e.target.value)} />
            </div>
            <div className="space-y-1">
              <Label>{t("Report type")}</Label>
              <Select value={importKind} onValueChange={setImportKind}>
                <SelectTrigger>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="auto">{t("All")}</SelectItem>
                  {KIND_OPTIONS.filter((o) => o.value !== "all").map((o) => (
                    <SelectItem key={o.value} value={o.value}>
                      {o.label}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setImportOpen(false)}>
              {t("Cancel")}
            </Button>
            <Button onClick={doImport} disabled={!importPath.trim() || busy}>
              <DownloadIcon className="rotate-180" /> {t("Import")}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </div>
  );
}
