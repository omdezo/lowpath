import { t as tr } from "../i18n";
import { useEffect, useRef, useState } from "react";
import { Loader2, ShieldAlert } from "lucide-react";
import { api, describeError } from "../api";
import type { Platform } from "../types";

interface Props {
  platform: Platform;
  down: boolean;
  onOpenNetwork: () => void;
  onError: (msg: string, title?: string) => void;
}

// How long to wait for the elevated copy to take over before assuming the
// administrator prompt was cancelled.
const RESTART_GRACE_MS = 30_000;

// Route mode is selected but capture can't start in this process. Offers a
// restart with administrator rights when the platform can ask for them, and
// proxy mode otherwise. The server decides which (platform.can_elevate), so
// this component has no OS checks.
export function CaptureBanner({ platform, down, onOpenNetwork, onError }: Props) {
  const [state, setState] = useState<"idle" | "busy" | "restarting">("idle");
  const sawDown = useRef(false);
  const canElevate = platform.can_elevate && !platform.admin;

  useEffect(() => {
    if (down) sawDown.current = true;
  }, [down]);

  useEffect(() => {
    if (state !== "restarting") return;
    const t = window.setTimeout(() => {
      // If the service went away, the elevated copy is starting; the
      // bootstrap refresh after reconnect decides what to show.
      if (sawDown.current) return;
      setState("idle");
      onError(tr("Lowpath is still running without the rights route mode needs. If you cancelled the prompt, try again."), tr("Not restarted"));
    }, RESTART_GRACE_MS);
    return () => window.clearTimeout(t);
  }, [state, onError]);

  const elevate = async () => {
    setState("busy");
    sawDown.current = false;
    try {
      await api.elevate();
      setState("restarting");
    } catch (e) {
      setState("idle");
      const d = describeError(e, tr("Couldn't restart with more rights"));
      onError(d.msg, d.title);
    }
  };

  // The server words the restart for its OS (UAC, polkit, the macOS
  // administrator dialog).
  const elevateHint = platform.elevate_hint || tr("Restart Lowpath as administrator to fix this.");
  const reason = platform.capture.reason || (canElevate ? tr("administrator rights are needed") : tr("the capture driver isn't available"));

  return (
    <div className="banner banner-warn" role="alert">
      <ShieldAlert size={16} style={{ flex: "none" }} />
      <span style={{ flex: 1 }}>
        <b>{tr("Route mode can't capture game traffic:")}</b> {tr(reason)}.{tr(" ")}
        {canElevate ? (
          platform.service?.state === "not_installed" ? (
            // Only where `lowpathsvc install` works (Windows today): the
            // other OSes report "unsupported".
            <>
              {tr(elevateHint).replace(/\.$/, "")}{tr(", or install the background service once with")}{tr(" ")}
              <code className="inline-code">lowpathsvc install</code>{tr(" so it never asks again.")}</>
          ) : (
            tr(elevateHint)
          )
        ) : (
          <>{tr("Use")}{tr(" ")}
            <button className="link" onClick={onOpenNetwork}>{tr("Proxy mode")}</button>{tr(" ")}{tr("instead.")}</>
        )}
      </span>
      {canElevate && (
        <button className="btn btn-xs" onClick={elevate} disabled={state !== "idle"} style={{ flex: "none" }}>
          {state !== "idle" && <Loader2 size={13} className="spin" />}
          {tr(state === "restarting" ? "Restarting…" : platform.elevate_action || "Restart as administrator")}
        </button>
      )}
    </div>
  );
}
