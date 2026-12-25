import type { Metadata } from "next";
import "./globals.css";

export const metadata: Metadata = {
  title: {
    default: "VaultRun — Secure AI Agent Runtime",
    template: "%s · VaultRun",
  },
  description:
    "Self-hosted secure sandbox runtime for AI agents. Isolated Docker sessions, MCP tools, and an HMAC-signed audit trail.",
  icons: {
    icon: [
      { url: "/brand/favicon.svg", type: "image/svg+xml" },
      { url: "/brand/favicon-32.png", type: "image/png", sizes: "32x32" },
    ],
    apple: [{ url: "/brand/apple-touch-icon.png", sizes: "180x180" }],
  },
  openGraph: {
    title: "VaultRun — Secure AI Agent Runtime",
    description:
      "Self-hosted secure sandbox runtime for AI agents. Isolated Docker sessions and a 75-tool MCP server.",
    siteName: "VaultRun",
    type: "website",
  },
  twitter: {
    card: "summary",
    title: "VaultRun — Secure AI Agent Runtime",
    description:
      "Self-hosted secure sandbox runtime for AI agents. Isolated Docker sessions and a 75-tool MCP server.",
  },
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body className="bg-[#0a0a0f] text-slate-200">{children}</body>
    </html>
  );
}
