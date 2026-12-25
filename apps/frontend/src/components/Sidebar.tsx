"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { usePathname } from "next/navigation";
import {
  LayoutDashboard,
  Terminal,
  FileText,
  ScrollText,
  KeyRound,
  LogOut,
  ShieldCheck,
  Archive,
  Package,
  DollarSign,
  ClipboardCheck,
  BookOpen,
} from "lucide-react";
import { cn } from "@/lib/utils";
import { useApiKey } from "@/components/ApiKeyGate";
import { useOrg } from "@/components/OrgContext";
import { APP_VERSION } from "@/lib/version";
import { useServerInfo, isolationLabel } from "@/lib/serverInfo";
import { api } from "@/lib/api";
import { VaultRunLogo } from "@/components/VaultRunLogo";
import { formatActorDisplay } from "@/lib/ssoDisplay";

type NavItem = { href: string; label: string; icon: typeof LayoutDashboard; masterOnly?: boolean };

const nav: NavItem[] = [
  { href: "/dashboard", label: "Dashboard", icon: LayoutDashboard },
  { href: "/sessions", label: "Sessions", icon: Terminal },
  { href: "/approvals", label: "Approvals", icon: ClipboardCheck },
  { href: "/snapshots", label: "Snapshots", icon: Archive },
  { href: "/artifacts", label: "Artifacts", icon: Package },
  { href: "/costs", label: "Costs", icon: DollarSign },
  { href: "/keys", label: "API Keys", icon: KeyRound, masterOnly: true },
  { href: "/audit", label: "Audit Logs", icon: ScrollText },
  { href: "/policy", label: "Policy", icon: ShieldCheck, masterOnly: true },
];

type SidebarProps = {
  mobileOpen?: boolean;
  onNavigate?: () => void;
  onOpenGuide?: () => void;
};

export function Sidebar({ mobileOpen = false, onNavigate, onOpenGuide }: SidebarProps) {
  const pathname = usePathname();
  const { apiKey, clearApiKey, isMaster, keyName, isSSO } = useApiKey();
  const { orgs, orgId, setOrgId } = useOrg();
  const info = useServerInfo();
  const [pendingApprovals, setPendingApprovals] = useState(0);
  const actor = formatActorDisplay(keyName);

  useEffect(() => {
    let live = true;
    const load = () => {
      api.approvals
        .list("pending_approval")
        .then((rows) => {
          if (live) setPendingApprovals(rows.length);
        })
        .catch(() => {
          if (live) setPendingApprovals(0);
        });
    };
    load();
    const t = setInterval(load, 30000);
    return () => {
      live = false;
      clearInterval(t);
    };
  }, [apiKey]);

  return (
    <aside
      className={cn(
        "w-56 shrink-0 flex flex-col bg-[#0d0d14] border-r border-slate-800",
        "fixed inset-y-0 left-0 z-50 transition-transform duration-200 ease-out",
        "lg:static lg:translate-x-0",
        mobileOpen ? "translate-x-0" : "-translate-x-full lg:translate-x-0"
      )}
    >
      <div className="hidden lg:flex items-center px-4 py-5 border-b border-slate-800">
        <VaultRunLogo size="sm" />
      </div>
      <div className="lg:hidden h-3 shrink-0" aria-hidden="true" />

      {orgs.length > 0 && (
        <div className="px-3 py-3 border-b border-slate-800">
          <label htmlFor="org-select" className="block text-xs uppercase tracking-wide text-slate-300 mb-1.5">
            Organization
          </label>
          <select
            id="org-select"
            value={orgId ?? ""}
            onChange={(e) => setOrgId(e.target.value || null)}
            className="w-full bg-slate-900 border border-slate-700 rounded-md px-2 py-1.5 text-xs text-slate-200 focus:outline-none focus:border-indigo-500"
          >
            <option value="">Personal / all</option>
            {orgs.map((o) => (
              <option key={o.id} value={o.id}>
                {o.name} ({o.role})
              </option>
            ))}
          </select>
        </div>
      )}

      <nav aria-label="Main" className="flex-1 px-2 py-3 space-y-0.5 overflow-y-auto">
        {nav
          .filter((item) => !item.masterOnly || isMaster === true)
          .map(({ href, label, icon: Icon }) => {
            const active = pathname === href || (href !== "/" && pathname.startsWith(href));
            return (
              <Link
                key={href}
                href={href}
                onClick={onNavigate}
                aria-current={active ? "page" : undefined}
                className={cn(
                  "flex items-center gap-3 px-3 py-2 rounded-md text-sm transition-colors",
                  active
                    ? "bg-indigo-900/40 text-indigo-300"
                    : "text-slate-300 hover:bg-slate-800/50 hover:text-slate-200"
                )}
              >
                <Icon className="w-4 h-4 shrink-0" />
                <span className="flex-1">{label}</span>
                {href === "/approvals" && pendingApprovals > 0 && (
                  <span className="min-w-[1.25rem] rounded-full bg-amber-600/90 px-1.5 py-0.5 text-center text-[10px] font-semibold text-white">
                    {pendingApprovals > 99 ? "99+" : pendingApprovals}
                  </span>
                )}
              </Link>
            );
          })}
      </nav>

      <div className="px-2 py-3 border-t border-slate-800 space-y-1">
        {apiKey && (
          <div className="px-3 py-1.5 text-xs text-slate-200">
            <div className="flex items-center gap-2 min-w-0">
              <div className="truncate font-mono" title={keyName ?? undefined}>
                {actor.label}
              </div>
              {actor.badge && (
                <span className="shrink-0 rounded px-1.5 py-0.5 text-[10px] font-medium uppercase tracking-wide bg-indigo-900/50 text-indigo-200 border border-indigo-800/60">
                  {actor.badge}
                </span>
              )}
            </div>
            {isMaster !== null && (
              <div className="text-slate-300 mt-0.5">
                {isMaster ? "Master key" : isSSO ? "Single sign-on" : "Standard key"}
              </div>
            )}
          </div>
        )}
        {onOpenGuide && (
          <button
            type="button"
            onClick={() => {
              onOpenGuide();
              onNavigate?.();
            }}
            className="w-full flex items-center gap-2 px-3 py-2 rounded-md text-xs text-slate-200 hover:bg-slate-800/50 hover:text-white transition-colors"
          >
            <BookOpen className="w-3.5 h-3.5" />
            Guide
          </button>
        )}
        <button
          type="button"
          onClick={() => {
            clearApiKey();
            onNavigate?.();
          }}
          className="w-full flex items-center gap-2 px-3 py-2 rounded-md text-xs text-slate-200 hover:bg-slate-800/50 hover:text-white transition-colors"
        >
          <LogOut className="w-3.5 h-3.5" />
          {isSSO ? "Sign out" : "Disconnect"}
        </button>
        <div className="flex items-center gap-1.5 px-3 py-1 text-xs text-slate-200">
          <FileText className="w-3 h-3" />
          <span
            title={
              info
                ? `API ${info.version}${info.edition_detail ? ` · ${info.edition_detail}` : ""} · sandboxes: ${isolationLabel(info)}`
                : undefined
            }
          >
            v{APP_VERSION}
            {info && ` · ${info.edition === "enterprise" ? "Enterprise" : "Community"}`}
          </span>
        </div>
      </div>
    </aside>
  );
}
