# Drives the native "open file" dialog of ssh-tunnel.exe, which the private key
# import brings up. Used by e2e-windows.mjs; nothing here needs the foreground,
# so a person can keep working while a check runs.
#   -List                 print the folder the dialog shows
#   -Choose -Path <file>  type the path into the File name box and press Enter
#   -Cancel               press the Cancel button
# -Match tells the intended ssh-tunnel.exe apart when more than one runs (a
# part of its command line, such as the data directory).
param(
    [switch]$List,
    [switch]$Choose,
    [switch]$Cancel,
    [string]$Path = "",
    [string]$Match = ""
)
$ErrorActionPreference = "Stop"
Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
Add-Type @"
using System;
using System.Text;
using System.Runtime.InteropServices;
public static class DialogDriver {
    public delegate bool EnumProc(IntPtr h, IntPtr l);
    [DllImport("user32.dll")] public static extern bool EnumWindows(EnumProc f, IntPtr l);
    [DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(IntPtr h, out uint pid);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern int GetClassName(IntPtr h, StringBuilder s, int n);
    [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr h);
    [DllImport("user32.dll")] public static extern IntPtr GetDlgItem(IntPtr h, int id);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern IntPtr FindWindowEx(IntPtr parent, IntPtr after, string cls, string title);
    [DllImport("user32.dll", CharSet = CharSet.Unicode)] public static extern IntPtr SendMessage(IntPtr h, uint msg, IntPtr w, string l);
    [DllImport("user32.dll")] public static extern bool PostMessage(IntPtr h, uint msg, IntPtr w, IntPtr l);
    [DllImport("user32.dll")] public static extern bool IsWindow(IntPtr h);

    public static IntPtr Find(uint want) {
        IntPtr found = IntPtr.Zero;
        EnumWindows((h, l) => {
            uint pid; GetWindowThreadProcessId(h, out pid);
            if (pid == want && IsWindowVisible(h)) {
                var c = new StringBuilder(256); GetClassName(h, c, 256);
                if (c.ToString() == "#32770") { found = h; return false; }
            }
            return true;
        }, IntPtr.Zero);
        return found;
    }

    static bool Gone(IntPtr dlg) {
        for (int i = 0; i < 20; i++) {
            if (!IsWindow(dlg) || !IsWindowVisible(dlg)) return true;
            System.Threading.Thread.Sleep(150);
        }
        return false;
    }

    // The File name box is a combo box (id 1148): ComboBoxEx32, then ComboBox,
    // then the Edit itself. The dialog keeps its own copy of the name, which
    // only updates when the edit reports changes, so the text is "typed" as
    // characters rather than set.
    public static string Choose(IntPtr dlg, string path) {
        IntPtr box = GetDlgItem(dlg, 1148);
        if (box == IntPtr.Zero) return "NO_FILENAME_BOX";
        IntPtr combo = FindWindowEx(box, IntPtr.Zero, "ComboBox", null);
        IntPtr edit = combo == IntPtr.Zero ? IntPtr.Zero : FindWindowEx(combo, IntPtr.Zero, "Edit", null);
        if (edit == IntPtr.Zero) return "NO_FILENAME_EDIT";
        SendMessage(edit, 0x000C, IntPtr.Zero, ""); // WM_SETTEXT
        foreach (char ch in path) PostMessage(edit, 0x0102, (IntPtr)ch, (IntPtr)1); // WM_CHAR
        System.Threading.Thread.Sleep(400);
        PostMessage(edit, 0x0100, (IntPtr)13, IntPtr.Zero); // Enter
        PostMessage(edit, 0x0101, (IntPtr)13, IntPtr.Zero);
        return Gone(dlg) ? "CHOSEN" : "STILL_OPEN";
    }

    public static string Cancel(IntPtr dlg) {
        PostMessage(dlg, 0x0111, (IntPtr)2, GetDlgItem(dlg, 2)); // WM_COMMAND, Cancel
        return Gone(dlg) ? "CANCELLED" : "STILL_OPEN";
    }
}
"@
$proc = Get-CimInstance Win32_Process -Filter "Name='ssh-tunnel.exe'"
if ($Match) {
    $proc = $proc | Where-Object { $_.CommandLine -like "*$Match*" }
}
$proc = $proc | Select-Object -First 1
if (-not $proc) { "NO_PROCESS"; exit 1 }

$hwnd = [IntPtr]::Zero
for ($i = 0; $i -lt 40 -and $hwnd -eq [IntPtr]::Zero; $i++) {
    $hwnd = [DialogDriver]::Find([uint32]$proc.ProcessId)
    if ($hwnd -eq [IntPtr]::Zero) { Start-Sleep -Milliseconds 250 }
}
if ($hwnd -eq [IntPtr]::Zero) { "NO_DIALOG"; exit 1 }

if ($List) {
    $dialog = [System.Windows.Automation.AutomationElement]::FromHandle($hwnd)
    $all = $dialog.FindAll([System.Windows.Automation.TreeScope]::Descendants, [System.Windows.Automation.Condition]::TrueCondition)
    foreach ($e in $all) {
        # The address bar's name is "Address: C:\folder" in the system language.
        $name = $e.Current.Name
        if ($name -match '^(.*): ([A-Za-z]:\\.*)$') { $Matches[2]; exit 0 }
    }
    "NO_ADDRESS_BAR"
    exit 1
}
if ($Choose) { [DialogDriver]::Choose($hwnd, $Path); exit 0 }
if ($Cancel) { [DialogDriver]::Cancel($hwnd); exit 0 }
"nothing to do"
exit 2
