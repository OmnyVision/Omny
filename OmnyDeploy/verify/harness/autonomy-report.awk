# Public summary and failure artifact share a strict, whole-line allowlist.
/^Request\/background control attempts [0-9]+ [0-9]+$/ ||
/^Server stopped, remaining_ms [0-9]+ [0-9]+ [0-9]+ receipts and rows PASS$/ ||
/^Catalogue (omny-logs|logs-secondary) samples=[0-9]+ unavailable=[0-9]+ longest=[0-9]+\.[0-9]+s GET503=[0-9]+\/[0-9]+$/ ||
/^Catalogue GET pairs=[0-9]+ joint503=[0-9]+ ratio=([0-9]+\.[0-9]+%|N\/A) unmatched=[0-9]+\/[0-9]+$/ ||
/^Catalogue relay restored cursor=[0-9]+ recovery=[0-9]+\.[0-9]+s PASS$/ ||
/^Control restored replicas=2 recovery=[0-9]+\.[0-9]+s PASS$/ { print; next }

!phases { next }

/^(Mixed batch and cross-replica delivery|Lease expired while blocked|Expiry and background recovery|Both Logs stopped, independent metrics and Agent restart|v0.2.0 Agent refused extended outbox) PASS$/ ||
/^Catalogue (missing|deleted|stale) fenced through Refresh and Sync PASS$/ ||
/^(Host removal, reuse and unaffected host delivery|Epoch fence, restart and certificate replacement) PASS$/ ||
/^Stock Compose offline startup PASS server=off restored=1 GET=200 remaining_ms=[0-9]+->[0-9]+$/ ||
/^--- (PASS|FAIL): Test(OfflineIdentityAndAssignment|RestoreRejectsPartialState) \([0-9]+\.[0-9]+s\)$/ { print }
