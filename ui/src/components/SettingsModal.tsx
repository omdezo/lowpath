import { t as tr, useLanguage, setLanguage, type Language } from "../i18n";
import { useState, type ReactNode } from "react";
import { Activity, AlertTriangle, Check, Cpu, Download, Gauge, Network, Server, SlidersHorizontal, Wifi, Wrench, X } from "lucide-react";
import { api } from "../api";
import type { CaptureMode, Platform, RelayView, Settings } from "../types";
import { cap } from "../util";
import { Modal, Toggle } from "./Bits";
import { Connection } from "./Connection";
import { OtherSoftware } from "./Conflicts";
import { RelaysPane } from "./RelaysPane";
import { ServiceRow } from "./ServiceRow";
import { Diagnostics } from "./Diagnostics";

export type SettingsTab = "general" | "network" | "relays" | "diagnostics" | "optimization" | "advanced";

interface Props {
  initialTab?: SettingsTab;
  settings: Settings;
  relays: RelayView[];
  platform: Platform | null;
  version: string;
  demo: boolean;
  onChange: (s: Settings) => void;
  onRelaysChanged: () => void;
  onRemap: () => void;
  onClose: () => void;
  onError: (msg: string, title?: string) => void;
}

export function SettingsModal(props: Props) {
  const language = useLanguage();
  const { initialTab, settings, relays, platform, version, demo, onChange, onRelaysChanged, onRemap, onClose, onError } = props;
  const [tab, setTab] = useState<SettingsTab>(initialTab ?? "network");
  const [saved, setSaved] = useState(false);

  const set = async (patch: Partial<Settings>) => {
    const next = { ...settings, ...patch };
    onChange(next); // optimistic
    try {
      onChange(await api.saveSettings(next));
      setSaved(true);
      window.setTimeout(() => setSaved(false), 1400);
    } catch {
      onChange(settings);
    }
  };

  const tabs: { id: SettingsTab; label: string; icon: ReactNode }[] = [
    { id: "general", label: tr("General"), icon: <SlidersHorizontal size={16} /> },
    { id: "network", label: tr("Network"), icon: <Network size={16} /> },
    { id: "relays", label: tr("Relays"), icon: <Server size={16} /> },
    { id: "diagnostics", label: tr("Diagnostics"), icon: <Activity size={16} /> },
    { id: "optimization", label: tr("Optimization"), icon: <Gauge size={16} /> },
    { id: "advanced", label: tr("Advanced"), icon: <Wrench size={16} /> },
  ];

  const captureMode: CaptureMode = settings.capture_mode ?? "proxy";

  return (
    <Modal title={tr("Settings")} onClose={onClose} className="settings">
      <div className="modal-head">
        <h2>{tr("Settings")}</h2>
        {saved && (
          <span className="saved" style={{ marginLeft: 12 }}>
            <Check size={13} />{tr(" Saved")}</span>
        )}
        <button className="btn btn-ghost icon-btn close" onClick={onClose} aria-label={tr("Close settings")}>
          <X size={18} />
        </button>
      </div>
      <div className="settings-body">
        <nav className="settings-nav" role="tablist" aria-orientation="vertical">
          {tabs.map((t) => (
            <button key={t.id} role="tab" aria-selected={tab === t.id} onClick={() => setTab(t.id)}>
              {t.icon}
              {tr(t.label)}
            </button>
          ))}
        </nav>
        <div className="settings-pane" role="tabpanel" key={tab} aria-label={tr(tabs.find((t) => t.id === tab)?.label)}>
          {tab === "general" && (
            <>
              <h3>{tr("General")}</h3>
              <Row t={tr("Theme")} d={tr("Dark is the default.")}>
                <div className="segmented">
                  {(["dark", "light"] as const).map((th) => (
                    <button key={th} role="radio" aria-checked={settings.theme === th} onClick={() => set({ theme: th })}>
                      {tr(cap(th))}
                    </button>
                  ))}
                </div>
              </Row>
              <Row t={tr("Launch on Windows start")} d={tr("Start Lowpath when you sign in.")} soon>
                <Toggle label={tr("Launch on start")} checked={false} disabled onChange={() => {}} />
              </Row>
              <Row t={tr("Minimize to tray")} d={tr("Keep Lowpath running in the system tray when the window closes.")} soon>
                <Toggle label={tr("Minimize to tray")} checked={false} disabled onChange={() => {}} />
              </Row>
              <Row t={tr("Language")} d={tr("Display language. Changes apply immediately.")}>
                <select className="select language-select" aria-label={tr("Language")} value={language} onChange={e => setLanguage(e.target.value as Language)}>
                  <option value="zh-CN" lang="zh-CN">简体中文</option>
                  <option value="en" lang="en">English</option>
                </select>
              </Row>
            </>
          )}

          {tab === "network" && (
            <>
              <h3>{tr("Network")}</h3>
              <Connection />
              {!demo && <OtherSoftware />}
              <div className="muted" style={{ fontSize: 12.5, marginTop: 10, marginBottom: 6 }}>{tr("Changes take effect the next time you press Apply Routes.")}</div>
              <div className="setting" style={{ flexDirection: "column", alignItems: "stretch", gap: 10 }}>
                <div className="txt">
                  <div className="t" id="capture-mode-label">{tr("Capture mode")}</div>
                  <div className="d">{tr("How the game's packets reach Lowpath.")}{tr(demo ? " The demo's simulated game client always uses proxy mode." : "")}</div>
                </div>
                <div className="choices" role="radiogroup" aria-labelledby="capture-mode-label">
                  {CAPTURE_MODES.map((m) => (
                    <button key={m.id} className="choice" role="radio" aria-checked={captureMode === m.id} onClick={() => set({ capture_mode: m.id })}>
                      <span className="radio" />
                      <span>
                        <span className="t">
                          {tr(m.title)}
                          {m.id === "route" && <span className="tag tag-accent">{tr("Recommended")}</span>}
                        </span>
                        <span className="d">{tr(m.desc(platform?.os))}</span>
                      </span>
                    </button>
                  ))}
                </div>
                {captureMode === "route" && platform && !platform.capture.available && !demo && (
                  <div className="note-warn">
                    <AlertTriangle size={14} />
                    <span>{tr("Route mode can't start right now: ")}{tr(platform.capture.reason || "the capture driver is unavailable")}.</span>
                  </div>
                )}
              </div>
              <ServiceRow platform={platform} demo={demo} />
              <Row t={tr("Packet duplication")} d={tr("How many routes carry every packet. More copies = smoother, but uses more upload bandwidth. Auto picks 2–4 from measured loss.")}>
                <div className="segmented">
                  {([0, 1, 2, 4] as const).map((v) => (
                    <button key={v} role="radio" aria-checked={settings.dup_level === v} onClick={() => set({ dup_level: v })}>
                      {tr({ 0: "Auto", 1: "Off", 2: "Balanced", 4: "Max" }[v])}
                    </button>
                  ))}
                </div>
              </Row>
              <Row t={tr("Auto-switch routes")} d={tr("Replace a route that degrades with a clearly better one, mid-session.")}>
                <Toggle label={tr("Auto-switch routes")} checked={settings.auto_switch} onChange={(v) => set({ auto_switch: v })} />
              </Row>
              <Row t={tr("Kill switch")} d={tr("If every route goes down, block game traffic instead of falling back to your normal connection.")}>
                <Toggle label={tr("Kill switch")} checked={settings.kill_switch} onChange={(v) => set({ kill_switch: v })} />
              </Row>
              <Row t={tr("Analyze when a game is selected")} d={tr("Probe all routes as soon as you pick a game.")}>
                <Toggle label={tr("Auto analyze")} checked={settings.auto_analyze} onChange={(v) => set({ auto_analyze: v })} />
              </Row>
              <Row t={tr("Stop when the game closes")} d={tr("Tear routes down automatically once the game's process exits.")}>
                <Toggle label={tr("Stop on game exit")} checked={settings.stop_on_game_exit} onChange={(v) => set({ stop_on_game_exit: v })} />
              </Row>
            </>
          )}

          {tab === "relays" && <RelaysPane relays={relays} settings={settings} onSettings={set} onRelaysChanged={onRelaysChanged} />}

          {tab === "diagnostics" && <Diagnostics onError={onError} wifiTuning={settings.wifi_tuning ?? true} />}

          {tab === "optimization" && (
            <>
              <h3>{tr("Optimization")}</h3>
              <Row
                t={tr("Pause Wi-Fi scans while boosting")}
                d={tr("Wi-Fi adapters leave the channel every so often to look for other networks, which shows up as regular lag spikes. While a game is boosted over Wi-Fi, Lowpath pauses those scans and turns on the adapter's streaming mode; both go back to normal when the boost ends, the Wi-Fi reconnects or Lowpath closes.")}
                icon={<Wifi size={18} />}
              >
                <Toggle label={tr("Pause Wi-Fi scans while boosting")} checked={settings.wifi_tuning ?? true} onChange={(v) => set({ wifi_tuning: v })} />
              </Row>
              <Row t={tr("Traffic Shaper")} d={tr("Prioritize game packets over downloads and streams on this PC.")} soon icon={<Gauge size={18} />}>
                <Toggle label={tr("Traffic Shaper")} checked={false} disabled onChange={() => {}} />
              </Row>
              <Row t={tr("FPS Boost")} d={tr("Reversible OS tweaks: game priority, power plan, Game Mode.")} soon icon={<Cpu size={18} />}>
                <Toggle label={tr("FPS Boost")} checked={false} disabled onChange={() => {}} />
              </Row>
              <Row t={tr("Multi-Internet")} d={tr("Send the game stream over two connections at once (e.g. Ethernet + 4G).")} soon icon={<Network size={18} />}>
                <Toggle label={tr("Multi-Internet")} checked={false} disabled onChange={() => {}} />
              </Row>
            </>
          )}

          {tab === "advanced" && (
            <>
              <h3>{tr("Advanced")}</h3>
              <Row t={tr("Diagnostics report")} d={tr("Settings, last analysis and live engine stats as JSON. Relay keys are left out.")}>
                <a className="btn" href="/api/diagnostics" download="lowpath-report.json">
                  <Download size={15} />{tr(" Export")}</a>
              </Row>
              <Row t={tr("Re-map routes")} d={tr("Run the startup latency sweep to every relay again.")}>
                <button className="btn" onClick={onRemap}>{tr("Re-map")}</button>
              </Row>
              <Row t={tr("About")} d={tr(`Lowpath v${version} · ${demo ? "simulated demo network" : "configured relays"}`)}>
                <span />
              </Row>
            </>
          )}
        </div>
      </div>
    </Modal>
  );
}

// desc takes the platform's OS: route mode needs different rights on each.
const CAPTURE_MODES: { id: CaptureMode; title: string; desc: (os?: string) => string }[] = [
  {
    id: "route",
    title: "Route mode",
    desc: (os) =>
      tr("Captures the game's traffic automatically, with nothing to change in the game. ") +
      (os === "linux" ? tr("Needs root rights or the CAP_NET_ADMIN and CAP_NET_RAW capabilities.") : tr("Needs administrator rights.")),
  },
  {
    id: "proxy",
    title: "Proxy mode",
    desc: () => tr("Point the game at a local Lowpath port. Only works for games that let you type a server address."),
  },
];

function Row({ t, d, soon, icon, children }: { t: string; d: string; soon?: boolean; icon?: ReactNode; children: ReactNode }) {
  return (
    <div className="setting">
      {icon && <span className="muted">{icon}</span>}
      <div className="txt">
        <div className="t">
          {tr(t)}
          {soon && <span className="soon">{tr("Coming soon")}</span>}
        </div>
        <div className="d">{tr(d)}</div>
      </div>
      {children}
    </div>
  );
}
