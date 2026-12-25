"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { Terminal, Activity, Shield, HardDrive, ClipboardCheck, ListChecks, FileKey2 } from "lucide-react";
import { api } from "@/lib/api";
import { StatusBadge } from "@/components/StatusBadge";
import { Notice } from "@/components/ui/Notice";
import { Time } from "@/components/ui/Time";
import { useServerInfo, isolationLabel } from "@/lib/serverInfo";
import type { Session } from "@/types";

export default function DashboardPage() {
  const [sessions, setSessions] = useState<Session[]>([]);
  const [total, setTotal] = useState(0);
  const [pendingApprovals, setPendingApprovals] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const router = useRouter();
  const info = useServerInfo();

  useEffect(() => {
    let live = true;
    Promise.all([
      api.sessions.list(1, 200),
      api.approvals.list("pending_approval").catch(() => [] as Awaited<ReturnType<typeof api.approvals.list>>),
    ])
      .then(([sess, approvals]) => {
        if (!live) return;
        setSessions(sess.sessions);
        setTotal(sess.pagination?.total ?? sess.sessions.length);
        setPendingApprovals(approvals.length);
      })
      .catch((e: unknown) => {
        if (live) setError(e instanceof Error ? e.message : "Could not load sessions");
      })
      .finally(() => {
        if (live) setLoading(false);
      });
    return () => {
      live = false;
    };
  }, []);

  const running = sessions.filter((s) => s.status === "running").length;
  const stopped = sessions.filter((s) => s.status === "stopped").length;

  const gvisor = !!info?.sandbox.gvisor;
  const securityLabel = info ? isolationLabel(info) : "…";
  const securityColor = !info
    ? "text-slate-300"
    : gvisor
      ? "text-emerald-400"
      : "text-amber-400";

  const stepEnforce = info?.step_enforce === true;
  const evidenceEnabled = !!info?.evidence.enabled;
  const evidenceHybrid = info?.evidence.hybrid !== false && evidenceEnabled;

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-semibold text-slate-100">Dashboard</h1>
        <p className="text-slate-300 text-sm mt-1">
          VaultRun — self-hosted secure AI agent runtime
        </p>
      </div>

      {error && (
        <Notice tone="error" title="Could not load sessions">
          {error}
        </Notice>
      )}

      <div className="grid grid-cols-2 lg:grid-cols-4 gap-4">
        {[
          { label: "Active Sessions", value: running, icon: Terminal, color: "text-green-400" },
          { label: "Total Sessions", value: total, icon: Activity, color: "text-indigo-400" },
          { label: "Stopped", value: stopped, icon: HardDrive, color: "text-slate-300" },
          { label: "Security", value: securityLabel, icon: Shield, color: securityColor },
        ].map(({ label, value, icon: Icon, color }) => (
          <div key={label} className="bg-[#0f0f1a] border border-slate-800 rounded-lg p-4">
            <div className="flex items-center justify-between mb-2">
              <span className="text-xs text-slate-200 uppercase tracking-wide">{label}</span>
              <Icon className={`w-4 h-4 ${color}`} />
            </div>
            <div className={`text-2xl font-semibold ${color}`}>{value}</div>
          </div>
        ))}
      </div>

      <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
        <Link
          href="/approvals"
          className="bg-[#0f0f1a] border border-slate-800 hover:border-slate-700 rounded-lg p-4 flex items-center gap-4 transition-colors group"
        >
          <div className="flex items-center justify-center w-9 h-9 rounded-lg bg-amber-900/30 border border-amber-800/40 group-hover:bg-amber-900/50 transition-colors">
            <ClipboardCheck className="w-4 h-4 text-amber-300" />
          </div>
          <div>
            <div className="text-sm font-medium text-slate-200">Pending Approvals</div>
            <div className="text-xs text-slate-300">
              {pendingApprovals === 0 ? "None waiting" : `${pendingApprovals} waiting for a decision`}
            </div>
          </div>
        </Link>

        <div className="bg-[#0f0f1a] border border-slate-800 rounded-lg p-4 flex items-center gap-4">
          <div className="flex items-center justify-center w-9 h-9 rounded-lg bg-indigo-900/30 border border-indigo-800/40">
            <ListChecks className="w-4 h-4 text-indigo-300" />
          </div>
          <div>
            <div className="text-sm font-medium text-slate-200">Step Enforcement</div>
            <div className={`text-xs ${stepEnforce ? "text-emerald-300" : "text-slate-300"}`}>
              {info == null ? "Loading…" : stepEnforce ? "STEP_ENFORCE on — runs need a step_id" : "Optional — steps not required globally"}
            </div>
          </div>
        </div>

        <div className="bg-[#0f0f1a] border border-slate-800 rounded-lg p-4 flex items-center gap-4">
          <div className="flex items-center justify-center w-9 h-9 rounded-lg bg-emerald-900/30 border border-emerald-800/40">
            <FileKey2 className="w-4 h-4 text-emerald-300" />
          </div>
          <div>
            <div className="text-sm font-medium text-slate-200">Evidence Signing</div>
            <div className={`text-xs ${evidenceEnabled ? "text-emerald-300" : "text-slate-300"}`}>
              {!info
                ? "Loading…"
                : evidenceEnabled
                  ? evidenceHybrid
                    ? "Ed25519 + ML-DSA-44"
                    : "Ed25519"
                  : "Disabled — set EVIDENCE_SIGNING_KEY"}
            </div>
          </div>
        </div>
      </div>

      <div>
        <div className="flex items-center justify-between mb-3">
          <h2 className="text-sm font-medium text-slate-300 uppercase tracking-wide">
            Recent Sessions
          </h2>
          <Link href="/sessions" className="text-xs text-indigo-300 hover:text-indigo-200">
            View all →
          </Link>
        </div>

        <div className="bg-[#0f0f1a] border border-slate-800 rounded-lg overflow-hidden">
          {loading ? (
            <div className="p-6 text-center text-slate-300 text-sm" role="status">
              Loading…
            </div>
          ) : sessions.length === 0 ? (
            <div className="p-6 text-center text-slate-300 text-sm">
              No sessions yet.{" "}
              <Link href="/sessions" className="text-indigo-300 underline">
                Create one
              </Link>
            </div>
          ) : (
            <table className="w-full text-sm">
              <thead>
                <tr className="border-b border-slate-800 text-xs text-slate-200 uppercase tracking-wide">
                  <th scope="col" className="px-4 py-3 text-left">
                    Session
                  </th>
                  <th className="px-4 py-3 text-left">Image / Mode</th>
                  <th className="px-4 py-3 text-left">Status</th>
                  <th className="px-4 py-3 text-left">Created</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-800/50">
                {sessions.slice(0, 10).map((s) => (
                  <tr
                    key={s.id}
                    onClick={() => router.push(`/sessions/${s.id}`)}
                    className="hover:bg-slate-800/20 transition-colors cursor-pointer"
                  >
                    <td className="px-4 py-3">
                      <Link
                        href={`/sessions/${s.id}`}
                        onClick={(e) => e.stopPropagation()}
                        className="font-mono text-indigo-200 text-xs hover:underline"
                      >
                        {s.name || `${s.id.slice(0, 8)}…`}
                      </Link>
                    </td>
                    <td className="px-4 py-3 text-slate-200 font-mono text-xs">
                      {s.steps_only ? "steps-only" : s.image}
                    </td>
                    <td className="px-4 py-3">
                      <StatusBadge status={s.status} />
                    </td>
                    <td className="px-4 py-3 text-slate-200 text-xs">
                      <Time value={s.created_at} />
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </div>
      </div>
    </div>
  );
}
