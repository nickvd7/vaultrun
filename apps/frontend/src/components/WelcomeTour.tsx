"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import { X } from "lucide-react";

const STORAGE_KEY = "vaultrun_welcome_tour_dismissed";

const STEPS = [
  {
    title: "Overview & isolation",
    body: "VaultRun runs agent commands in isolated sandboxes on your infrastructure. Network is off by default; every action lands in a signed audit trail.",
  },
  {
    title: "Sessions & Steps",
    body: "Create a container session to run commands, or a steps-only session for business-step policies (no Docker). Declared steps can be spent once on runs and other effects.",
  },
  {
    title: "Policy & Approvals",
    body: "OPA Rego and optional step policies decide what is allowed. When a step needs a person, it appears under Approvals — approve, deny, or abort from the dashboard.",
  },
  {
    title: "Audit & hybrid evidence",
    body: "Audit logs are HMAC-chained. Export a session evidence pack signed with Ed25519 and ML-DSA-44 for offline verification.",
  },
  {
    title: "First action",
    body: "Open Sessions to create a sandbox, or Approvals if you already have waiting steps. Reopen this guide anytime from the sidebar.",
  },
] as const;

export function isWelcomeTourDismissed(): boolean {
  if (typeof window === "undefined") return true;
  try {
    return localStorage.getItem(STORAGE_KEY) === "1";
  } catch {
    return true;
  }
}

export function WelcomeTour({
  open,
  onClose,
}: {
  open: boolean;
  onClose: () => void;
}) {
  const [step, setStep] = useState(0);

  const dismiss = useCallback(() => {
    try {
      localStorage.setItem(STORAGE_KEY, "1");
    } catch {
      /* ignore */
    }
    onClose();
  }, [onClose]);

  useEffect(() => {
    if (open) setStep(0);
  }, [open]);

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      e.preventDefault();
      dismiss();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [open, dismiss]);

  if (!open) return null;

  const current = STEPS[step];
  const last = step === STEPS.length - 1;

  return (
    <div
      className="fixed inset-0 z-[60] flex items-center justify-center bg-black/70 p-4"
      role="dialog"
      aria-modal="true"
      aria-labelledby="welcome-tour-title"
    >
      <div className="w-full max-w-md rounded-xl border border-slate-700 bg-[#0f0f1a] shadow-xl">
        <div className="flex items-start justify-between gap-3 border-b border-slate-800 px-5 py-4">
          <div>
            <p className="text-xs uppercase tracking-wide text-slate-400">
              Getting started · {step + 1}/{STEPS.length}
            </p>
            <h2 id="welcome-tour-title" className="mt-1 text-lg font-semibold text-slate-100">
              {current.title}
            </h2>
          </div>
          <button
            type="button"
            onClick={dismiss}
            className="rounded-md p-1.5 text-slate-400 hover:bg-slate-800 hover:text-slate-200"
            aria-label="Close guide"
          >
            <X className="h-4 w-4" />
          </button>
        </div>
        <div className="px-5 py-4">
          <p className="text-sm leading-relaxed text-slate-300">{current.body}</p>
          {last && (
            <div className="mt-4 flex flex-wrap gap-2 text-sm">
              <Link
                href="/sessions"
                onClick={dismiss}
                className="rounded-md bg-indigo-600 px-3 py-1.5 text-white hover:bg-indigo-500"
              >
                Open Sessions
              </Link>
              <Link
                href="/approvals"
                onClick={dismiss}
                className="rounded-md border border-slate-600 px-3 py-1.5 text-slate-200 hover:bg-slate-800"
              >
                Open Approvals
              </Link>
            </div>
          )}
        </div>
        <div className="flex items-center justify-between border-t border-slate-800 px-5 py-3">
          <button
            type="button"
            onClick={dismiss}
            className="text-xs text-slate-400 hover:text-slate-200"
          >
            Skip
          </button>
          <div className="flex gap-2">
            {step > 0 && (
              <button
                type="button"
                onClick={() => setStep((s) => s - 1)}
                className="rounded-md border border-slate-700 px-3 py-1.5 text-sm text-slate-300 hover:bg-slate-800"
              >
                Back
              </button>
            )}
            {!last ? (
              <button
                type="button"
                onClick={() => setStep((s) => s + 1)}
                className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm text-white hover:bg-indigo-500"
              >
                Next
              </button>
            ) : (
              <button
                type="button"
                onClick={dismiss}
                className="rounded-md bg-indigo-600 px-3 py-1.5 text-sm text-white hover:bg-indigo-500"
              >
                Done
              </button>
            )}
          </div>
        </div>
      </div>
    </div>
  );
}
