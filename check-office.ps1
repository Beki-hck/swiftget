# Opens every Word (.docx) and Excel (.xlsx) file in a folder with the real
# Word and Excel, out of sight, and checks they open without complaint.
# Used by test.ps1 for "Grab from page". Prints one line per file and
# "OFFICE OK" at the end, or "OFFICE PROBLEM: ..." and exits 1.
#
#   powershell -ExecutionPolicy Bypass -File check-office.ps1 -Folder <folder>
param([Parameter(Mandatory = $true)][string]$Folder)

$ErrorActionPreference = 'Stop'
$docs = @(Get-ChildItem -LiteralPath $Folder -Recurse -File | Where-Object { $_.Extension -eq '.docx' -and $_.Name -notlike '~$*' })
$books = @(Get-ChildItem -LiteralPath $Folder -Recurse -File | Where-Object { $_.Extension -eq '.xlsx' -and $_.Name -notlike '~$*' })
if ($docs.Count + $books.Count -eq 0) { Write-Host "OFFICE PROBLEM: no Word or Excel files in $Folder"; exit 1 }
$bad = @()

if ($docs.Count) {
  try { $w = New-Object -ComObject Word.Application } catch { $w = $null }
  if (-not $w) { Write-Host "  (Word is not installed: Word files not opened)" }
  else {
    $w.Visible = $false; $w.DisplayAlerts = 0
    try {
      foreach ($f in $docs) {
        try {
          $d = $w.Documents.Open($f.FullName, $false, $true, $false)
          Write-Host ("  Word opens {0}: {1} paragraphs, {2} pictures, {3} tables" -f $f.Name, $d.Paragraphs.Count, $d.InlineShapes.Count, $d.Tables.Count)
          $d.Close($false)
        } catch { $bad += "$($f.Name): $($_.Exception.Message)" }
      }
    } finally { $w.Quit() | Out-Null }
  }
}
if ($books.Count) {
  try { $x = New-Object -ComObject Excel.Application } catch { $x = $null }
  if (-not $x) { Write-Host "  (Excel is not installed: Excel files not opened)" }
  else {
    $x.Visible = $false; $x.DisplayAlerts = $false
    try {
      foreach ($f in $books) {
        try {
          $b = $x.Workbooks.Open($f.FullName, 0, $true)
          Write-Host ("  Excel opens {0}: {1} sheet(s), first is '{2}'" -f $f.Name, $b.Worksheets.Count, $b.Worksheets.Item(1).Name)
          $b.Close($false)
        } catch { $bad += "$($f.Name): $($_.Exception.Message)" }
      }
    } finally { $x.Quit() | Out-Null }
  }
}
if ($bad.Count) { Write-Host ("OFFICE PROBLEM: " + ($bad -join '; ')); exit 1 }
Write-Host "OFFICE OK"

