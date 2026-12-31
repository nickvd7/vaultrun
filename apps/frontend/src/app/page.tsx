import Link from "next/link";
import { APP_VERSION } from "@/lib/version";
import { VaultRunLogo } from "@/components/VaultRunLogo";
import {
  AWS_SERVICES,
  DATABASE_BACKENDS,
  MCP_TOOLS,
  MCP_TOOLS_WITH_FLOWD,
  MCP_TOOL_GROUPS,
  MCP_TRANSPORTS,
} from "@/lib/productStats";
import {
  Terminal,
  Globe,
  Lock,
  ScrollText,
  Zap,
  ArrowRight,
  Box,
  Cpu,
  Database,
  Cloud,
  GitPullRequest,
  FolderOpen,
  ChevronRight,
  KeyRound,
  Users,
  Shield,
} from "lucide-react";

const features = [
  {
    icon: Box,
    title: "Isolated Docker Sandboxes",
    desc: "Every session runs in its own container with dropped Linux capabilities, seccomp filtering, and zero host access.",
  },
  {
    icon: Shield,
    title: "Zero-Trust Security",
    desc: "API key auth, path-traversal prevention, non-root execution, optional network isolation, and HMAC-signed audit logs.",
  },
  {
    icon: Globe,
    title: `MCP-Native (${MCP_TOOLS} tools)`,
    desc: `Built-in Model Context Protocol server exposes ${MCP_TOOLS} tools over stdio or HTTP (+${MCP_TOOLS_WITH_FLOWD - MCP_TOOLS} Flowd when enabled) — works with Claude, OpenAI, OpenRouter, and any MCP client.`,
  },
  {
    icon: KeyRound,
    title: "Enterprise SSO (OIDC & SAML)",
    desc: "Federate with Okta, Azure AD, Google Workspace, or any OIDC/SAML 2.0 IdP — PKCE, signed assertions, server-side session revocation, and auto-provisioned API keys.",
  },
  {
    icon: Users,
    title: "Multi-Tenant Orgs & RBAC",
    desc: "Group sessions under organizations with viewer/executor/admin roles — share sandboxes across a team without handing out the master key.",
  },
  {
    icon: Cloud,
    title: "AWS Integrations",
    desc: "Native tools for S3, SSM Parameter Store, Secrets Manager, and Lambda — with explicit opt-in and audit logging for every call.",
  },
  {
    icon: Database,
    title: "Database Access",
    desc: "Query and mutate SQLite, PostgreSQL, and MongoDB directly from your agent. Generate Mongoose schemas from live collections.",
  },
  {
    icon: GitPullRequest,
    title: "GitHub CI Runner",
    desc: "Webhook-driven CI that runs your PR test suite inside a VaultRun sandbox and posts results back with Slack and Teams notifications.",
  },
  {
    icon: FolderOpen,
    title: "Filesystem & S3 Artifacts",
    desc: "Scoped filesystem access with allowlist, S3 artifact storage with presigned URLs, and a local fallback — no extra infrastructure needed.",
  },
  {
    icon: Lock,
    title: "Fully Self-Hosted",
    desc: "Your code, your data, your infrastructure. No telemetry, no SaaS dependency, no data leaving your network.",
  },
  {
    icon: ScrollText,
    title: "Immutable Audit Trail",
    desc: "Every action is logged with HMAC signatures — searchable, tamper-evident, and exportable to your SIEM.",
  },
  {
    icon: Zap,
    title: "Fast & Scalable",
    desc: "Warm container pool, async job queues via Redis, and Prometheus metrics — ready for production workloads.",
  },
];

const mcpConfig = `{
  "mcpServers": {
    "vaultrun": {
      "command": "vaultrun-mcp",
      "env": {
        "VAULTRUN_BASE_URL": "http://localhost:8080",
        "VAULTRUN_API_KEY": "vr_your_key"
      }
    }
  }
}`;

const mcpHTTPConfig = `# HTTP transport (for OpenAI, OpenRouter, custom agents)
MCP_TRANSPORT=http \\
MCP_AUTH_TOKEN=your-secret \\
VAULTRUN_BASE_URL=http://localhost:8080 \\
VAULTRUN_API_KEY=vr_your_key \\
./vaultrun-mcp

# POST /mcp — JSON-RPC 2.0
# Authorization: Bearer your-secret`;

const ssoConfig = `# OIDC — Okta, Azure AD, Google Workspace, Keycloak, Auth0
OIDC_ISSUER_URL=https://your-tenant.okta.com
OIDC_CLIENT_ID=...
OIDC_CLIENT_SECRET=...
SSO_SESSION_SECRET=$(openssl rand -hex 32)

# SAML 2.0 — Okta, AD FS, OneLogin, …
SAML_IDP_METADATA_URL=https://idp.example.com/metadata
SAML_CERT_FILE=./certs/sp.crt
SAML_KEY_FILE=./certs/sp.key

# → /auth/oidc/login or /auth/saml/login`;

const ciConfig = `# GitHub webhook → VaultRun sandbox → PR comment
GITHUB_TOKEN=ghp_... \\
GITHUB_WEBHOOK_SECRET=your-secret \\
VAULTRUN_BASE_URL=http://vaultrun \\
VAULTRUN_API_KEY=vr_... \\
SLACK_WEBHOOK_URL=https://hooks.slack.com/... \\
./ci-runner`;

const panel = "bg-[#0a0a0a] border border-[#1f1f1f] rounded-xl";
const panelSoft = "bg-[#0d0d0d] border border-[#333] rounded-xl";
const btnPrimary =
  "inline-flex items-center justify-center gap-2 px-5 py-2.5 rounded-[4px] bg-[#f2f2f2] text-black text-sm font-medium hover:bg-black hover:text-[#f2f2f2] border border-[#f2f2f2] transition-colors";
const btnGhost =
  "inline-flex items-center justify-center gap-2 px-5 py-2.5 rounded-[4px] border border-[#333] text-[#f2f2f2] text-sm font-medium hover:border-[#f2f2f2] transition-colors";

export default function LandingPage() {
  return (
    <div className="min-h-screen bg-black text-[#f2f2f2] font-mono flex flex-col">
      {/* Nav */}
      <header className="border-b border-[#1f1f1f] sticky top-0 z-10 bg-black/90 backdrop-blur">
        <div className="max-w-[1120px] mx-auto px-4 sm:px-7 h-[60px] flex items-center justify-between">
          <div className="flex items-center gap-3">
            <VaultRunLogo size="sm" />
            <span className="text-xs px-2 py-0.5 rounded border border-[#333] text-[#a3a3a3]">
              v{APP_VERSION}
            </span>
          </div>
          <div className="flex items-center gap-3">
            <a
              href="https://github.com/nickvd7/vaultrun"
              target="_blank"
              rel="noopener noreferrer"
              className="hidden sm:inline-flex items-center gap-1.5 px-3 py-2 rounded-md border border-[#333] text-[#a3a3a3] hover:text-[#f2f2f2] hover:border-[#f2f2f2] text-sm transition-colors"
            >
              GitHub
            </a>
            <Link href="/dashboard" className={btnPrimary}>
              Open Dashboard <ArrowRight className="w-3.5 h-3.5" />
            </Link>
          </div>
        </div>
      </header>

      {/* Hero */}
      <section className="relative overflow-hidden">
        <div
          aria-hidden="true"
          className="pointer-events-none absolute inset-0 opacity-80"
          style={{
            backgroundImage: "radial-gradient(#1f1f1f 1px, transparent 1px)",
            backgroundSize: "22px 22px",
            maskImage: "linear-gradient(180deg, #000 0, transparent 85%)",
            WebkitMaskImage: "linear-gradient(180deg, #000 0, transparent 85%)",
          }}
        />
        <div className="relative max-w-[1120px] mx-auto px-4 sm:px-7 pt-20 pb-16 text-center">
          <p className="text-xs uppercase tracking-[0.08em] text-[#6b6b6b] mb-5">
            Open source · self-hosted · no SaaS
          </p>
          <h1 className="text-[clamp(28px,6vw,52px)] font-bold tracking-[-0.03em] leading-[1.15] mb-6">
            Secure sandbox runtime
            <br />
            <em className="not-italic font-normal text-[#a3a3a3]">for AI agents</em>
          </h1>
          <p className="text-lg text-[#a3a3a3] max-w-2xl mx-auto mb-10 leading-relaxed">
            VaultRun gives your AI agents isolated Docker containers to execute code,
            query databases, call cloud APIs, and manage files — safely, on your own infrastructure.
          </p>
          <div className="flex items-center justify-center gap-3 flex-wrap">
            <Link href="/dashboard" className={btnPrimary}>
              Open Dashboard <ArrowRight className="w-4 h-4" />
            </Link>
            <a
              href="https://github.com/nickvd7/vaultrun"
              target="_blank"
              rel="noopener noreferrer"
              className={btnGhost}
            >
              View on GitHub
            </a>
            <a
              href="https://vaultrun.dev/docs/"
              target="_blank"
              rel="noopener noreferrer"
              className={btnGhost}
            >
              Docs
            </a>
          </div>

          <div className="mt-16 grid grid-cols-2 sm:grid-cols-4 gap-3 max-w-3xl mx-auto">
            {[
              { value: String(MCP_TOOLS), label: "MCP tools" },
              { value: String(MCP_TRANSPORTS), label: "transports (stdio + HTTP)" },
              { value: String(DATABASE_BACKENDS), label: "database backends" },
              { value: String(AWS_SERVICES), label: "AWS services" },
            ].map(({ value, label }) => (
              <div key={label} className={`${panel} p-4 text-center`}>
                <div className="text-2xl font-bold text-[#f2f2f2]">{value}</div>
                <div className="text-xs text-[#a3a3a3] mt-1">{label}</div>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* Features grid */}
      <section className="max-w-[1120px] mx-auto px-4 sm:px-7 pb-20 border-t border-[#1f1f1f] pt-16">
        <h2 className="text-[clamp(24px,3.4vw,36px)] font-semibold tracking-[-0.02em] text-center mb-3">
          Everything you need for secure agent execution
        </h2>
        <p className="text-[#a3a3a3] text-center text-sm mb-10 max-w-xl mx-auto">
          Same product story as vaultrun.dev — sandboxes, MCP, audit, and opt-in reach.
        </p>
        <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-3 gap-4">
          {features.map(({ icon: Icon, title, desc }) => (
            <div key={title} className={`${panel} p-6 hover:border-[#333] transition-colors`}>
              <div className="flex items-center gap-3 mb-3">
                <div className="flex items-center justify-center w-9 h-9 rounded-[4px] border border-[#333] bg-[#0d0d0d]">
                  <Icon className="w-4 h-4 text-[#f2f2f2]" />
                </div>
                <h3 className="font-medium text-sm">{title}</h3>
              </div>
              <p className="text-[#a3a3a3] text-sm leading-relaxed">{desc}</p>
            </div>
          ))}
        </div>
      </section>

      {/* MCP tools overview */}
      <section className="max-w-[1120px] mx-auto px-4 sm:px-7 pb-20">
        <div className={`${panel} p-8 md:p-10`}>
          <div className="flex items-center gap-2 mb-2">
            <Cpu className="w-4 h-4 text-[#a3a3a3]" />
            <span className="text-xs uppercase tracking-widest text-[#a3a3a3] font-medium">
              {MCP_TOOLS} MCP tools
            </span>
          </div>
          <h2 className="text-xl font-semibold mb-2">All capabilities, one MCP server</h2>
          <p className="text-[#a3a3a3] text-sm mb-8 max-w-2xl">
            Every VaultRun feature is exposed as an MCP tool — sandboxes, databases, cloud
            resources, browser, verify, and tasks. {MCP_TOOLS} registered by default;
            {` ${MCP_TOOLS_WITH_FLOWD}`} with <code className="text-[#f2f2f2]">MCP_FLOWD_ENABLED</code>.
          </p>
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
            {MCP_TOOL_GROUPS.map(({ label, tools }) => (
              <div key={label} className={`${panelSoft} p-4`}>
                <div className="text-xs font-medium text-[#a3a3a3] uppercase tracking-widest mb-3">
                  {label}
                </div>
                <ul className="space-y-1.5">
                  {tools.map((t) => (
                    <li key={t} className="flex items-center gap-2 text-xs text-[#cfcfcf]">
                      <ChevronRight className="w-3 h-3 text-[#6b6b6b] shrink-0" />
                      {t}
                    </li>
                  ))}
                </ul>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* MCP integration */}
      <section className="max-w-[1120px] mx-auto px-4 sm:px-7 pb-20">
        <div className={`${panel} p-8 md:p-12`}>
          <div className="grid md:grid-cols-2 gap-10 items-start">
            <div>
              <div className="flex items-center gap-2 mb-4">
                <Globe className="w-5 h-5 text-[#a3a3a3]" />
                <span className="text-xs uppercase tracking-widest text-[#a3a3a3] font-medium">
                  MCP integration
                </span>
              </div>
              <h2 className="text-2xl font-semibold mb-4">Works with any MCP-compatible AI</h2>
              <p className="text-[#a3a3a3] text-sm leading-relaxed mb-4">
                Add VaultRun to <strong className="text-[#f2f2f2]">Claude Desktop</strong>,{" "}
                <strong className="text-[#f2f2f2]">Claude Code</strong>, or any platform that
                supports the Model Context Protocol — via stdio for Claude, or HTTP for OpenAI,
                OpenRouter, and custom agents.
              </p>
              <ul className="space-y-2 mb-6">
                {[
                  "stdio transport — zero config for Claude Desktop / Claude Code",
                  "HTTP transport — JSON-RPC 2.0 over POST /mcp",
                  "Bearer token auth + per-IP rate limiting",
                  "TLS via Let's Encrypt or static cert",
                ].map((item) => (
                  <li key={item} className="flex items-start gap-2 text-sm text-[#a3a3a3]">
                    <ChevronRight className="w-4 h-4 text-[#6b6b6b] shrink-0 mt-0.5" />
                    {item}
                  </li>
                ))}
              </ul>
              <Link href="/dashboard" className={btnPrimary}>
                Open Dashboard <ArrowRight className="w-3.5 h-3.5" />
              </Link>
            </div>
            <div className="space-y-4">
              <div>
                <div className="flex items-center gap-2 mb-2">
                  <Terminal className="w-3.5 h-3.5 text-[#6b6b6b]" />
                  <span className="text-xs text-[#6b6b6b]">claude_desktop_config.json</span>
                </div>
                <pre className={`${panelSoft} p-5 text-xs text-[#cfcfcf] overflow-x-auto leading-relaxed`}>
                  {mcpConfig}
                </pre>
              </div>
              <div>
                <div className="flex items-center gap-2 mb-2">
                  <Terminal className="w-3.5 h-3.5 text-[#6b6b6b]" />
                  <span className="text-xs text-[#6b6b6b]">HTTP transport (OpenAI / OpenRouter)</span>
                </div>
                <pre className={`${panelSoft} p-5 text-xs text-[#cfcfcf] overflow-x-auto leading-relaxed`}>
                  {mcpHTTPConfig}
                </pre>
              </div>
            </div>
          </div>
        </div>
      </section>

      {/* Enterprise SSO */}
      <section className="max-w-[1120px] mx-auto px-4 sm:px-7 pb-20">
        <div className={`${panel} p-8 md:p-12`}>
          <div className="grid md:grid-cols-2 gap-10 items-start">
            <div>
              <div className="flex items-center gap-2 mb-4">
                <KeyRound className="w-5 h-5 text-[#a3a3a3]" />
                <span className="text-xs uppercase tracking-widest text-[#a3a3a3] font-medium">
                  Identity federation
                </span>
              </div>
              <h2 className="text-2xl font-semibold mb-4">Bring your own identity provider</h2>
              <p className="text-[#a3a3a3] text-sm leading-relaxed mb-4">
                Let your team sign in to the dashboard with the IdP they already use. VaultRun speaks
                both <strong className="text-[#f2f2f2]">OpenID Connect</strong> (Authorization Code +
                PKCE) and <strong className="text-[#f2f2f2]">SAML 2.0</strong> — auto-provisioning a
                scoped API key and a signed session on first login. No master-key sharing required.
              </p>
              <ul className="space-y-2 mb-6">
                {[
                  "Okta, Azure AD, Google Workspace, Keycloak, Auth0, AD FS, OneLogin",
                  "PKCE + state/nonce validation, XML signature verification, replay protection",
                  "HttpOnly + Secure session cookies with server-side revocation on logout",
                  "Org-aware RBAC: map IdP groups to viewer / executor / admin roles",
                ].map((item) => (
                  <li key={item} className="flex items-start gap-2 text-sm text-[#a3a3a3]">
                    <ChevronRight className="w-4 h-4 text-[#6b6b6b] shrink-0 mt-0.5" />
                    {item}
                  </li>
                ))}
              </ul>
              <div className="flex flex-wrap gap-3">
                <a
                  href="https://vaultrun.dev/#enterprise"
                  target="_blank"
                  rel="noopener noreferrer"
                  className={btnPrimary}
                >
                  Get Enterprise <ArrowRight className="w-3.5 h-3.5" />
                </a>
                <a
                  href="https://vaultrun.dev/enterprise.html"
                  target="_blank"
                  rel="noopener noreferrer"
                  className={btnGhost}
                >
                  Procurement one-pager
                </a>
                <a
                  href="https://github.com/nickvd7/vaultrun/blob/main/docs/sso-setup.md"
                  target="_blank"
                  rel="noopener noreferrer"
                  className={btnGhost}
                >
                  SSO setup guide
                </a>
              </div>
            </div>
            <div>
              <div className="flex items-center gap-2 mb-2">
                <Terminal className="w-3.5 h-3.5 text-[#6b6b6b]" />
                <span className="text-xs text-[#6b6b6b]">.env — SSO configuration</span>
              </div>
              <pre className={`${panelSoft} p-5 text-xs text-[#cfcfcf] overflow-x-auto leading-relaxed`}>
                {ssoConfig}
              </pre>
            </div>
          </div>
        </div>
      </section>

      {/* CI Runner */}
      <section className="max-w-[1120px] mx-auto px-4 sm:px-7 pb-20">
        <div className={`${panel} p-8 md:p-12`}>
          <div className="grid md:grid-cols-2 gap-10 items-start">
            <div>
              <div className="flex items-center gap-2 mb-4">
                <GitPullRequest className="w-5 h-5 text-[#a3a3a3]" />
                <span className="text-xs uppercase tracking-widest text-[#a3a3a3] font-medium">
                  CI Runner
                </span>
              </div>
              <h2 className="text-2xl font-semibold mb-4">GitHub CI in a VaultRun sandbox</h2>
              <p className="text-[#a3a3a3] text-sm leading-relaxed mb-4">
                Point a GitHub webhook at the CI runner and every PR automatically runs your test
                suite inside an isolated VaultRun sandbox. Results are posted back as a PR comment
                and commit status, with optional Slack and Teams notifications.
              </p>
              <ul className="space-y-2">
                {[
                  "HMAC-SHA256 webhook validation",
                  "Configurable test commands (JSON array)",
                  "Token-safe git clone via http.extraheader",
                  "Slack Block Kit + Teams Adaptive Card notifications",
                  "NOTIFY_ON_SUCCESS=false to suppress noise on green",
                ].map((item) => (
                  <li key={item} className="flex items-start gap-2 text-sm text-[#a3a3a3]">
                    <ChevronRight className="w-4 h-4 text-[#6b6b6b] shrink-0 mt-0.5" />
                    {item}
                  </li>
                ))}
              </ul>
            </div>
            <div>
              <div className="flex items-center gap-2 mb-2">
                <Terminal className="w-3.5 h-3.5 text-[#6b6b6b]" />
                <span className="text-xs text-[#6b6b6b]">ci-runner env</span>
              </div>
              <pre className={`${panelSoft} p-5 text-xs text-[#cfcfcf] overflow-x-auto leading-relaxed`}>
                {ciConfig}
              </pre>
            </div>
          </div>
        </div>
      </section>

      {/* Quick start */}
      <section className="max-w-[1120px] mx-auto px-4 sm:px-7 pb-24 border-t border-[#1f1f1f] pt-16">
        <div className="text-center mb-10">
          <h2 className="text-[clamp(24px,3.4vw,36px)] font-semibold tracking-[-0.02em] mb-3">
            Get started in minutes
          </h2>
          <p className="text-[#a3a3a3] text-sm">Prerequisites: Docker, Docker Compose, Go 1.27+</p>
        </div>
        <div className="grid md:grid-cols-3 gap-4">
          {[
            {
              step: "1",
              title: "Clone & configure",
              code: "git clone https://github.com/nickvd7/vaultrun\ncd vaultrun && cp .env.example .env\n# Set MASTER_API_KEY in .env",
            },
            {
              step: "2",
              title: "Start the stack",
              code: "make up\n# Starts API, Postgres, Redis,\n# and the dashboard at :3000",
            },
            {
              step: "3",
              title: "Create an API key",
              code: "make bootstrap-key\n# Use the key with the CLI, SDK,\n# or the MCP server",
            },
          ].map(({ step, title, code }) => (
            <div key={step} className={`${panel} p-6`}>
              <div className="flex items-center gap-3 mb-4">
                <div className="w-7 h-7 rounded-[4px] border border-[#f2f2f2] bg-[#f2f2f2] text-black flex items-center justify-center text-xs font-bold shrink-0">
                  {step}
                </div>
                <span className="font-medium text-sm">{title}</span>
              </div>
              <pre className="text-xs text-[#a3a3a3] leading-relaxed whitespace-pre-wrap">{code}</pre>
            </div>
          ))}
        </div>
      </section>

      {/* Footer */}
      <footer className="border-t border-[#1f1f1f] py-8">
        <div className="max-w-[1120px] mx-auto px-4 sm:px-7 flex flex-col sm:flex-row items-center justify-between gap-4 text-xs text-[#a3a3a3]">
          <div className="flex items-center gap-2">
            <VaultRunLogo size="sm" wordmark={false} />
            <span>VaultRun — self-hosted secure AI agent runtime</span>
          </div>
          <div className="flex items-center gap-4">
            <a
              href="https://vaultrun.dev/"
              target="_blank"
              rel="noopener noreferrer"
              className="hover:text-[#f2f2f2] transition-colors"
            >
              Homepage
            </a>
            <a
              href="https://github.com/nickvd7/vaultrun"
              target="_blank"
              rel="noopener noreferrer"
              className="hover:text-[#f2f2f2] transition-colors"
            >
              GitHub
            </a>
            <a
              href="https://github.com/nickvd7/vaultrun/blob/main/CHANGELOG.md"
              target="_blank"
              rel="noopener noreferrer"
              className="hover:text-[#f2f2f2] transition-colors"
            >
              Changelog
            </a>
            <span>v{APP_VERSION}</span>
          </div>
        </div>
      </footer>
    </div>
  );
}
