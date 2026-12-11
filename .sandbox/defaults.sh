# Local sandbox defaults. Copied from the template on first provisioning,
# then never touched again by nono-here.sh — edit freely.
#
# SANDBOX_COMMAND is substituted at provisioning time with the harness
# chosen (interactively or via NONO_HERE_HARNESS); the placeholder below
# must be left intact for that substitution to happen.
SANDBOX_COMMAND="cswap run --"
SANDBOX_COMMAND_DEFAULTS=(
    --allowed-tools "Grep Glob"
    --permission-mode auto
)
