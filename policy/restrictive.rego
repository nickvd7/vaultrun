package vaultrun

import rego.v1

# Example restrictive policy.
# Copy and adjust to match your threat model, then set:
#   OPA_POLICY_FILE=policy/restrictive.rego
#
# Command matching uses the basename (so /bin/sh matches "sh") and unwraps
# common wrappers (env, nohup, …) so "env sh" / "/usr/bin/env sh" are blocked.
# Includes production.rego's container-escape commands so restrictive is at
# least as strict as production for those tools.

# Commands that may never run, regardless of other rules.
blocked_commands := {
	"bash", "sh", "zsh", "fish", "dash", # shell interpreters
	"curl", "wget", "nc", "ncat", "socat", # network tools
	"sudo", "su", # privilege escalation
	"env", # bare env with no program; wrapped programs are checked below
	"nsenter", "unshare", "chroot", "mount", "umount", "pivot_root", # container escape
}

# Wrappers whose first real argument is the program to run.
wrapper_commands := {"env", "nohup", "nice", "stdbuf", "setsid", "command"}

cmd_basename(cmd) := b if {
	parts := split(cmd, "/")
	b := parts[count(parts) - 1]
}

is_skippable_wrapper_arg(base, arg) if {
	startswith(arg, "-")
}

is_skippable_wrapper_arg(base, arg) if {
	base == "env"
	contains(arg, "=")
	not startswith(arg, "-")
}

wrapped_basename := b if {
	base := cmd_basename(input.command)
	base in wrapper_commands
	indices := [idx | some idx; input.args[idx]]
	some i
	i == indices[_]
	arg := input.args[i]
	not is_skippable_wrapper_arg(base, arg)
	preceding := [input.args[j] | some j; j < i; j == indices[_]]
	count([1 | a := preceding[_]; not is_skippable_wrapper_arg(base, a)]) == 0
	b := cmd_basename(arg)
}

effective_command := b if {
	b := wrapped_basename
}

effective_command := b if {
	not wrapped_basename
	b := cmd_basename(input.command)
}

default allow_command := false

allow_command if {
	not effective_command in blocked_commands
}

deny_reason := r if {
	effective_command in blocked_commands
	r := concat("", ["command blocked by policy: ", effective_command])
}

# Allow reads anywhere; restrict writes to /workspace
default allow_file := false

allow_file if {
	not input.write
}

allow_file if {
	input.write
	startswith(input.path, "/workspace/")
}
