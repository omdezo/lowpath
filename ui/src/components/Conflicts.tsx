import { t as tr } from "../i18n";
import { useCallback, useEffect, useRef, useState } from "react";
import { AlertTriangle, Info, Layers, Loader2, RefreshCw, ShieldAlert, X } from "lucide-react";
import { api } from "../api";
import type { Conflict, ConflictReport } from "../types";

// What the conflict is, as the start of a sentence. The service sends the
// evidence, the action and the explanation; this only picks the verb.
export function headline(c: Conflict): string {
  if (c.level === "info") return tr("{0} is installed.", [c.name]);
  switch (c.kind) {
    case "vpn":
      return tr("{0} carries all your internet traffic.", [c.name]);
    case "packet_filter":
      return c.id === "windivert" ? tr("Another program loaded WinDivert.") : tr("{0} is loaded.", [c.name]);
    case "booster":
      return c.level === "block" ? tr("{0} is running.", [c.name]) : tr("{0}'s background service is running.", [c.name]);
    default:
      return tr("{0} is running.", [c.name]);
  }
}

function found(c: Conflict): string {
  const f = c.found ?? [];
  return f.length ? tr("Found: {0}.", [f.join("; ")]) : "";
}

// One conflict: what it is, what to do, and a one-click "Why?".
function ConflictRow({ c, compact }: { c: Conflict; compact?: boolean }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="conflict" data-level={c.level}>
      <span>
        <b>{tr(headline(c))}</b> {!compact && tr(c.action)}{tr(" ")}
        <button className="link" aria-expanded={open} onClick={() => setOpen((o) => !o)}>
          {tr(open ? "Hide" : "Why?")}
        </button>
      </span>
      {open && (
        <span className="banner-detail conflict-why">
          {compact && <>{tr(c.action)} </>}
          {tr(c.why)} {tr(found(c))}
        </span>
      )}
    </div>
  );
}

const HIDDEN_KEY = "lowpath.conflicts.hidden";

function readHidden(): string {
  try {
    return localStorage.getItem(HIDDEN_KEY) ?? "";
  } catch {
    return "";
  }
}

// ConflictBanner sits above every screen: running conflicts as a warning
// (red when route mode won't start next to them), installed-but-idle ones
// as a quiet note the player can dismiss until the list changes.
export function ConflictBanner({ report }: { report: ConflictReport }) {
  const all = report.conflicts ?? [];
  const active = all.filter((c) => c.level !== "info");
  const idle = all.filter((c) => c.level === "info");
  const idleKey = idle
    .map((c) => c.id)
    .sort()
    .join(",");
  const [hidden, setHidden] = useState(readHidden);

  const dismiss = () => {
    setHidden(idleKey);
    try {
      localStorage.setItem(HIDDEN_KEY, idleKey);
    } catch {
      // Only a convenience: the note hides for this visit anyway.
    }
  };

  if (active.length === 0 && (idle.length === 0 || hidden === idleKey)) return null;
  const blocking = active.some((c) => c.level === "block");
  return (
    <div className="conflicts">
      {active.length > 0 && (
        <div className={`banner ${blocking ? "banner-bad" : "banner-warn"}`} role="alert" aria-label={tr("Other network software")}>
          <ShieldAlert size={16} style={{ flex: "none", alignSelf: "flex-start", marginTop: 1 }} />
          <div className="conflict-list">
            {active.map((c) => (
              <ConflictRow key={c.id} c={c} />
            ))}
          </div>
        </div>
      )}
      {idle.length > 0 && hidden !== idleKey && (
        <div className="banner banner-info" aria-label={tr("Installed network software")}>
          <Info size={16} style={{ flex: "none", alignSelf: "flex-start", marginTop: 1 }} />
          <div className="conflict-list">
            {idle.map((c) => (
              <ConflictRow key={c.id} c={c} compact />
            ))}
            <span className="banner-detail">
              {tr(idle.length > 1 ? "Fine while they stay closed; don't run them" : "Fine while it stays closed; don't run it")}{tr(" at the same time as Lowpath.")}</span>
          </div>
          <button className="btn btn-ghost icon-btn" onClick={dismiss} aria-label={tr("Dismiss")} title={tr("Dismiss")} style={{ flex: "none", width: 24, height: 24, alignSelf: "flex-start" }}>
            <X size={14} />
          </button>
        </div>
      )}
    </div>
  );
}

const LEVEL_TAG: Record<Conflict["level"], string> = { block: "Close first", warn: "Check", info: "Installed" };

// OtherSoftware is the Settings → Network row: everything the check found,
// what it couldn't look at, and a "Check again" button.
export function OtherSoftware() {
  const [report, setReport] = useState<ConflictReport | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const alive = useRef(true);

  const load = useCallback(async (fresh: boolean) => {
    setBusy(true);
    setErr("");
    try {
      const r = await api.conflicts(fresh);
      if (alive.current) setReport(r);
    } catch (e) {
      if (alive.current) setErr(e instanceof Error && e.message ? e.message : tr("The check failed."));
    } finally {
      if (alive.current) setBusy(false);
    }
  }, []);

  useEffect(() => {
    alive.current = true;
    load(false);
    return () => {
      alive.current = false;
    };
  }, [load]);

  const list = report?.conflicts ?? [];
  const unchecked = report?.unchecked ?? [];
  const at = report?.at ? new Date(report.at) : null;
  const status = !report ? (busy ? tr("Checking…") : "—") : list.length === 0 ? (unchecked.length ? tr("Nothing found in what could be checked") : tr("None found")) : tr("{0} found", [list.length]);

  return (
    <div className="setting other-software" aria-busy={busy} data-testid="other-software">
      <span className="muted">
        <Layers size={18} />
      </span>
      <div className="txt">
        <div className="t">{tr("Other network software")}</div>
        <div className="conn-headline">{tr(status)}</div>
        {list.length > 0 && (
          <ul className="software-list">
            {list.map((c) => (
              <li key={c.id}>
                <span className={`tag software-tag software-${c.level}`}>{tr(LEVEL_TAG[c.level])}</span>
                <ConflictRow c={c} compact />
              </li>
            ))}
          </ul>
        )}
        {(err || unchecked.length > 0) && (
          <div className="note-warn">
            <AlertTriangle size={14} />
            <span>{tr(err || `Couldn't check ${unchecked.join("; ")}.`)}</span>
          </div>
        )}
        <div className="d">{tr("Other game boosters, packet filter drivers and VPNs that carry all traffic, found from running programs, services, installed apps and network adapters on this PC. Nothing is sent anywhere.")}{at && !Number.isNaN(at.getTime()) && <>{tr(" Checked at ")}{tr(at.toLocaleTimeString())}.</>}
        </div>
      </div>
      <button className="btn" onClick={() => load(true)} disabled={busy} title={tr("Check for other network software again")}>
        {busy ? <Loader2 size={15} className="spin" /> : <RefreshCw size={15} />}{tr(" Check again")}</button>
    </div>
  );
}
