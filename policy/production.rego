package vaultrun

import rego.v1

# Production starting point. It is not AllowAll: a sandbox may not run the
# commands that change namespaces or mount filesystems, and it may not write
# outside its workspace and /tmp. Copy this file and tighten it for the
# commands your agents actually need, then point OPA_POLICY_FILE at the copy.
#
# make prod-env mounts this file at /etc/vaultrun/policy.rego in the API.
#
# Command matching uses the basename (so /bin/mount and /usr/bin/mount match
# "mount") and unwraps common wrappers (env, nohup, …) so "env mount" is
# blocked the same way as "mount".

blocked_commands := {
	"nsenter", "unshare", "chroot", "mount", "umount", "pivot_root",
}

# Wrappers whose first real argument is the program to run.
wrapper_commands := {"env", "nohup", "nice", "stdbuf", "setsid", "command"}

cmd_basename(cmd) := b if {
	parts := split(cmd, "/")
	b := parts[count(parts) - 1]
}

# env accepts KEY=VAL assignments before the command; other wrappers only skip flags.
is_skippable_wrapper_arg(base, arg) if {
	startswith(arg, "-")
}

is_skippable_wrapper_arg(base, arg) if {
	base == "env"
	contains(arg, "=")
	not startswith(arg, "-")
}

# Basename of the wrapped program, when input.command is a known wrapper.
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

default allow_file := false

allow_file if {
	not input.write
}

allow_file if {
	input.write
	startswith(input.path, "/workspace/")
}

allow_file if {
	input.write
	startswith(input.path, "/tmp/")
}
