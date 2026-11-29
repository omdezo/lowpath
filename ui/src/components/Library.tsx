import { t as tr } from "../i18n";
import { useMemo, useState } from "react";
import { Plus, Star, Trash2 } from "lucide-react";
import type { Game } from "../types";
import { GameIcon } from "./GameArt";

type Tab = "all" | "fav" | "installed";

interface Props {
  games: Game[];
  recent: string[];
  query: string;
  selected: string | null;
  optimizingId: string | null;
  onSelect: (id: string) => void;
  onFavorite: (id: string) => void;
  onAddGame: () => void;
  onRemoveGame: (g: Game) => void;
}

export function Library({ games, recent, query, selected, optimizingId, onSelect, onFavorite, onAddGame, onRemoveGame }: Props) {
  const [tab, setTab] = useState<Tab>("all");

  const { top, rest } = useMemo(() => {
    const q = query.trim().toLowerCase();
    let list = games.filter((g) => !q || [g.name, g.genre, ...(g.aliases ?? [])].some(value => value.toLowerCase().includes(q)));
    if (tab === "fav") list = list.filter((g) => g.favorite);
    if (tab === "installed") list = list.filter((g) => g.installed || g.running);
    list = [...list].sort((a, b) => a.name.localeCompare(b.name));
    if (q || tab !== "all") return { top: [] as Game[], rest: list };
    // Running games first, then recently used, then A-Z.
    const pinned = new Set<string>([...games.filter((g) => g.running).map((g) => g.id), ...recent.slice(0, 4)]);
    const top = [...pinned].map((id) => list.find((g) => g.id === id)).filter((g): g is Game => !!g);
    return { top, rest: list.filter((g) => !pinned.has(g.id)) };
  }, [games, recent, query, tab]);

  const counts = {
    fav: games.filter((g) => g.favorite).length,
    installed: games.filter((g) => g.installed || g.running).length,
  };

  const row = (g: Game) => (
    <div key={g.id} className="game-item" style={{ position: "relative" }}>
      <button className="game-row" aria-current={selected === g.id} onClick={() => onSelect(g.id)}>
        <GameIcon game={g} size={32} />
        <span className="meta">
          <span className="name" style={{ display: "block" }}>
            {g.name}
          </span>
          <span className="sub">
            {optimizingId === g.id ? (
              <span className="badge-live">{tr("● Optimizing")}</span>
            ) : g.running ? (
              <span className="badge-live">{tr("● Running")}</span>
            ) : (
              g.genre
            )}
            {g.custom && !/custom/i.test(g.genre) && <span className="tag">{tr("Custom")}</span>}
          </span>
        </span>
        <span style={{ width: g.custom ? 54 : 26, flex: "none" }} />
      </button>
      {g.custom && (
        <button
          className="star remove"
          style={{ position: "absolute", right: 34, top: "50%", transform: "translateY(-50%)" }}
          aria-label={tr(`Remove ${g.name} from the library`)}
          title={tr("Remove custom game")}
          onClick={() => onRemoveGame(g)}
        >
          <Trash2 size={14} />
        </button>
      )}
      <button
        className="star"
        style={{ position: "absolute", right: 8, top: "50%", transform: "translateY(-50%)" }}
        aria-pressed={g.favorite}
        aria-label={tr(g.favorite ? `Remove ${g.name} from favorites` : `Add ${g.name} to favorites`)}
        onClick={() => onFavorite(g.id)}
      >
        <Star size={15} fill={g.favorite ? "currentColor" : "none"} />
      </button>
    </div>
  );

  return (
    <aside className="library" aria-label={tr("Game library")}>
      <div className="library-head">
        <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
          <div className="section-label">{tr("Game library")}</div>
          <button className="btn btn-xs btn-ghost" onClick={onAddGame} title={tr("Add a game that isn't in the list")}>
            <Plus size={14} />{tr(" Add game")}</button>
        </div>
        <div className="tabs" role="tablist">
          <button role="tab" aria-selected={tab === "all"} onClick={() => setTab("all")}>{tr("All")}</button>
          <button role="tab" aria-selected={tab === "fav"} onClick={() => setTab("fav")}>{tr("Favorites")}{tr(counts.fav ? ` ${counts.fav}` : "")}
          </button>
          <button role="tab" aria-selected={tab === "installed"} onClick={() => setTab("installed")}>{tr("Installed")}{tr(counts.installed ? ` ${counts.installed}` : "")}
          </button>
        </div>
      </div>
      <div className="game-list">
        {top.length > 0 && (
          <>
            <div className="group section-label">{tr("Recent")}</div>
            {top.map(row)}
            <div className="group section-label">{tr("All games")}</div>
          </>
        )}
        {rest.map(row)}
        {top.length + rest.length === 0 && (
          <div className="empty-list">
            {tr(tab === "fav"
              ? "No favorites yet. Hover a game and tap the star."
              : tab === "installed"
                ? "No supported games found on this PC."
                : `No games match “${query}”.`)}
          </div>
        )}
      </div>
    </aside>
  );
}
