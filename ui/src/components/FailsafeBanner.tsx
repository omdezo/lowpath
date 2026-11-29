import { t as tr } from "../i18n";
import { ShieldCheck, X } from "lucide-react";
import type { Failsafe } from "../types";

// Shown after a boost ended without the user asking: the capture failed
// open during this run ("stopped"), or the last run was closed or crashed
// mid-boost and this start cleaned up ("recovered"). The message comes from
// the service; the game is on the normal connection either way.
export function FailsafeBanner({ failsafe, onDismiss }: { failsafe: Failsafe; onDismiss: () => void }) {
  const title = failsafe.kind === "recovered" ? tr("Your last boost was cut short") : tr("Boost stopped to keep your game connected");
  return (
    <div className="banner banner-warn" role="alert" aria-label={tr("Boost ended")}>
      <ShieldCheck size={16} style={{ flex: "none" }} />
      <span style={{ flex: 1 }}>
        <b>{tr(title)}.</b> {tr(failsafe.message)}
        {failsafe.detail && <span className="banner-detail"> {tr(failsafe.detail)}</span>}{tr(" Press BOOST to start again.")}</span>
      <button className="btn btn-ghost icon-btn" onClick={onDismiss} aria-label={tr("Dismiss")} title={tr("Dismiss")} style={{ flex: "none", width: 24, height: 24 }}>
        <X size={14} />
      </button>
    </div>
  );
}
