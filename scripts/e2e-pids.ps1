# Prints the process ids of the running ssh-tunnel.exe instances whose
# command line contains -Match, one per line. Used by e2e-windows.mjs to find
# a restarted instance, which is no longer a child of the script.
param([string]$Match = "")
$procs = Get-CimInstance Win32_Process -Filter "Name='ssh-tunnel.exe'"
if ($Match) {
    $procs = $procs | Where-Object { $_.CommandLine -like "*$Match*" }
}
$procs | ForEach-Object { $_.ProcessId }
