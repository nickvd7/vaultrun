/** Format a whoami actor for the sidebar (SSO principals look like sso:oidc:email). */
export function formatActorDisplay(actor: string | null | undefined): {
  label: string;
  badge?: "OIDC" | "SAML";
} {
  if (!actor) return { label: "Signed in" };
  const m = /^sso:(oidc|saml):(.+)$/i.exec(actor);
  if (!m) {
    return { label: actor.length > 28 ? actor.slice(0, 28) + "…" : actor };
  }
  const kind = m[1].toLowerCase() === "saml" ? "SAML" : "OIDC";
  const identity = m[2];
  const label = identity.length > 28 ? identity.slice(0, 28) + "…" : identity;
  return { label, badge: kind };
}
