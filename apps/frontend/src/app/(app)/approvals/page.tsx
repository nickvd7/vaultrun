"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import { RefreshCw, Check, X, Ban } from "lucide-react";
import { api } from "@/lib/api";
import { useServerInfo } from "@/lib/serverInfo";
import { Notice } from "@/components/ui/Notice";
import { useToast } from "@/components/ui/Toast";
import { Time } from "@/components/ui/Time";
import { ConfirmDialog } from "@/components/ui/ConfirmDialog";
import type { Approval, ImpactPreview } from "@/types";

function riskClass(level: string | undefined) {
  switch (level) {
    case "high":
      return "text-red-300 border-red-800/60 bg-red-950/40";
    case "medium":
      return "text-amber-200 border-amber-800/50 bg-amber-950/30";
    default:
      return "text-emerald-200 border-emerald-800/50 bg-emerald-950/30";
  }
}

function reversibleLabel(value: ImpactPreview["reversible"]) {
  if (value === true) return "reversible";
  if (value === false) return "not reversible";
  return "reversibility unknown";
}

function ImpactBlock({ preview, digest, snapshotId }: { preview?: ImpactPreview; digest?: string; snapshotId?: string }) {
  if (!preview && !digest && !snapshotId) return null;
  return (
    <div className="mt-2 space-y-1.5 text-xs text-slate-300">
      {preview && (
        <div className="rounded-md border border-slate-800 bg-slate-950/40 p-2.5 space-y-1.5">
          <div className="flex flex-wrap items-center gap-2">
            <span className={`inline-flex px-1.5 py-0.5 rounded border uppercase tracking-wide ${riskClass(preview.risk_level)}`}>
              {preview.risk_level || "low"} risk
            </span>
            <span className="text-slate-400">{reversibleLabel(preview.reversible)}</span>
          </div>
          <p className="text-slate-200 leading-snug">{preview.summary}</p>
          {preview.affected_targets?.length > 0 && (
            <ul className="font-mono text-[11px] text-slate-400 space-y-0.5">
              {preview.affected_targets.map((t) => (
                <li key={t} className="truncate" title={t}>
                  {t}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
      <div className="flex flex-wrap gap-x-3 gap-y-1 text-[11px] text-slate-500 font-mono">
        {digest && <span title={digest}>args digest {digest.slice(0, 12)}…</span>}
        {snapshotId && (
          <Link href={`/snapshots`} className="text-indigo-400 hover:underline" title={snapshotId}>
            snapshot {snapshotId.slice(0, 8)}…
          </Link>
        )}
      </div>
    </div>
  );
}

export default function ApprovalsPage() {
  const toast = useToast();
  const info = useServerInfo();
  const policyMode = info?.step_approvals === "policy";
  const [rows, setRows] = useState<Approval[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [abortTarget, setAbortTarget] = useState<Approval | null>(null);

  const load = useCallback(() => {
    setLoading(true);
    setError(null);
    api.approvals
      .list("pending_approval")
      .then(setRows)
      .catch((e: unknown) => setError(e instanceof Error ? e.message : "Could not load approvals"))
      .finally(() => setLoading(false));
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  const decide = async (id: string, action: "approve" | "deny") => {
    setBusyId(id);
    try {
      if (action === "approve") await api.approvals.approve(id, "approved in dashboard");
      else await api.approvals.deny(id, "denied in dashboard");
      toast.success(action === "approve" ? "Approved" : "Denied");
      load();
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : "Decision failed");
    } finally {
      setBusyId(null);
    }
  };

  const abortSession = async () => {
    if (!abortTarget) return;
    setBusyId(abortTarget.id);
    try {
      await api.sessions.abort(abortTarget.session_id);
      toast.success("Session aborted");
      setAbortTarget(null);
      load();
    } catch (e: unknown) {
      toast.error(e instanceof Error ? e.message : "Abort failed");
    } finally {
      setBusyId(null);
    }
  };

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold text-slate-100">Approvals</h1>
          <p className="text-slate-300 text-sm mt-1">
            Review steps waiting for a person before they can continue. Each item includes a
            non-destructive impact preview before you decide.
          </p>
        </div>
        <button
          type="button"
          onClick={load}
          disabled={loading}
          className="flex items-center gap-1.5 px-3 py-2 text-sm text-slate-300 border border-slate-700 rounded-md hover:bg-slate-800 disabled:opacity-60"
        >
          <RefreshCw className={`w-3.5 h-3.5 ${loading ? "animate-spin" : ""}`} />
          Refresh
        </button>
      </div>

      {policyMode && (
        <Notice tone="info" title="Approvals follow the step policy">
          This server runs with <code className="font-mono text-slate-200">STEP_APPROVALS=policy</code>.
          Approve and deny happen in the step policy service (for example Praitos), not here. You can
          still abort a waiting session from this page.
          {info?.step_policy_configured && (
            <>
              {" "}
              See{" "}
              <Link href="/policy" className="text-indigo-300 underline">
                Policy
              </Link>{" "}
              for the configured Rego / command rules.
            </>
          )}
        </Notice>
      )}

      {error && (
        <Notice tone="error" title="Could not load approvals">
          {error}
        </Notice>
      )}

      <div className="bg-[#0f0f1a] border border-slate-800 rounded-lg overflow-hidden">
        {loading ? (
          <div className="p-6 text-center text-slate-300 text-sm" role="status">
            Loading…
          </div>
        ) : rows.length === 0 ? (
          <div className="p-6 text-center text-slate-300 text-sm">No pending approvals.</div>
        ) : (
          <table className="w-full text-sm">
            <thead>
              <tr className="border-b border-slate-800 text-xs text-slate-200 uppercase tracking-wide">
                <th className="px-4 py-3 text-left">Activity</th>
                <th className="px-4 py-3 text-left">Case</th>
                <th className="px-4 py-3 text-left">Session</th>
                <th className="px-4 py-3 text-left">Requested by</th>
                <th className="px-4 py-3 text-left">Created</th>
                <th className="px-4 py-3 text-right">Actions</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-800/50">
              {rows.map((a) => (
                <tr key={a.id} className="hover:bg-slate-800/20 align-top">
                  <td className="px-4 py-3 text-slate-100 font-medium">
                    <div>{a.activity}</div>
                    {a.reason_code && (
                      <div className="mt-1 font-mono text-[11px] text-slate-500">{a.reason_code}</div>
                    )}
                    <ImpactBlock
                      preview={a.impact_preview}
                      digest={a.args_digest}
                      snapshotId={a.snapshot_id}
                    />
                  </td>
                  <td className="px-4 py-3 font-mono text-xs text-slate-300">{a.case_id || "—"}</td>
                  <td className="px-4 py-3">
                    <Link
                      href={`/sessions/${a.session_id}`}
                      className="font-mono text-xs text-indigo-300 hover:underline"
                    >
                      {a.session_id.slice(0, 8)}…
                    </Link>
                  </td>
                  <td className="px-4 py-3 text-xs text-slate-300 font-mono truncate max-w-[10rem]" title={a.requested_by}>
                    {a.requested_by}
                  </td>
                  <td className="px-4 py-3 text-xs text-slate-300">
                    <Time value={a.created_at} />
                  </td>
                  <td className="px-4 py-3">
                    <div className="flex items-center justify-end gap-2">
                      {!policyMode && (
                        <>
                          <button
                            type="button"
                            disabled={busyId === a.id}
                            onClick={() => decide(a.id, "approve")}
                            className="inline-flex items-center gap-1 px-2 py-1 text-xs rounded bg-emerald-800/50 text-emerald-200 border border-emerald-700/50 hover:bg-emerald-800 disabled:opacity-60"
                          >
                            <Check className="w-3 h-3" /> Approve
                          </button>
                          <button
                            type="button"
                            disabled={busyId === a.id}
                            onClick={() => decide(a.id, "deny")}
                            className="inline-flex items-center gap-1 px-2 py-1 text-xs rounded bg-red-900/40 text-red-200 border border-red-800/50 hover:bg-red-900/60 disabled:opacity-60"
                          >
                            <X className="w-3 h-3" /> Deny
                          </button>
                        </>
                      )}
                      <button
                        type="button"
                        disabled={busyId === a.id}
                        onClick={() => setAbortTarget(a)}
                        className="inline-flex items-center gap-1 px-2 py-1 text-xs rounded border border-slate-600 text-slate-200 hover:bg-slate-800 disabled:opacity-60"
                        title="Abort the waiting session"
                      >
                        <Ban className="w-3 h-3" /> Abort
                      </button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>

      <ConfirmDialog
        open={!!abortTarget}
        title="Abort session?"
        message={
          abortTarget
            ? `Stop session ${abortTarget.session_id.slice(0, 8)}… and mark pending approvals as aborted.`
            : ""
        }
        confirmLabel="Abort session"
        busy={busyId === abortTarget?.id}
        onConfirm={abortSession}
        onCancel={() => setAbortTarget(null)}
      />
    </div>
  );
}
