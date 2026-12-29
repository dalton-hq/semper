// The shell's own state: the sidebar on wide screens (open or not, and its
// width, kept per browser), the drawer on narrow ones, the jump list and the
// Settings window. Routes use it for the menu button.
import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from "react";

const SIDEBAR_KEY = "semper.sidebar";
const WIDTH_KEY = "semper.sidebarWidth";
const NARROW = "(max-width: 760px)";

/** The sidebar's width in px: the default, and the least and most it can be dragged to. */
export const SIDEBAR_WIDTH = { initial: 264, min: 208, max: 440 } as const;

/** A width the sidebar can take: whole pixels, between the least and the most. */
export function clampSidebarWidth(w: number): number {
  if (!Number.isFinite(w)) return SIDEBAR_WIDTH.initial;
  return Math.round(Math.min(SIDEBAR_WIDTH.max, Math.max(SIDEBAR_WIDTH.min, w)));
}

function readWidth(): number {
  try {
    const raw = window.localStorage.getItem(WIDTH_KEY);
    return raw === null ? SIDEBAR_WIDTH.initial : clampSidebarWidth(Number.parseInt(raw, 10));
  } catch {
    return SIDEBAR_WIDTH.initial;
  }
}

function writeWidth(w: number): void {
  try {
    window.localStorage.setItem(WIDTH_KEY, String(w));
  } catch {
    // Storage is blocked: the sidebar starts at the default width next time.
  }
}

function readSidebar(): boolean {
  try {
    return window.localStorage.getItem(SIDEBAR_KEY) !== "closed";
  } catch {
    return true;
  }
}

function writeSidebar(open: boolean): void {
  try {
    window.localStorage.setItem(SIDEBAR_KEY, open ? "open" : "closed");
  } catch {
    // Storage is blocked: the sidebar opens next time, nothing breaks.
  }
}

export function isNarrow(): boolean {
  return typeof window !== "undefined" && typeof window.matchMedia === "function" && window.matchMedia(NARROW).matches;
}

/** A setup sheet something asked for. A new object each time, so asking twice opens it twice. */
export interface SetupAsk {
  provider: string;
}

interface ShellValue {
  sidebarOpen: boolean;
  /** The sidebar's width in px on wide screens. */
  sidebarWidth: number;
  /** Sets the width, kept between the least and the most, and remembers it. */
  setSidebarWidth: (w: number) => void;
  drawerOpen: boolean;
  jumpOpen: boolean;
  settingsOpen: boolean;
  /** The Settings section to open at, when something asked for one. */
  settingsSection: string | undefined;
  /** The connector platform whose setup sheet Settings opens with, when something asked for one. */
  settingsSetup: SetupAsk | undefined;
  /** Shows the agents: the drawer on a narrow screen, the sidebar otherwise. */
  showSidebar: () => void;
  hideSidebar: () => void;
  closeDrawer: () => void;
  setJumpOpen: (open: boolean) => void;
  setSettingsOpen: (open: boolean) => void;
  /**
   * Opens Settings at one section: an Inbox item about a mailbox opens
   * Mailboxes. With setup, Connections opens that platform's setup sheet.
   */
  openSettingsAt: (section: string, setup?: string) => void;
}

const ShellContext = createContext<ShellValue | null>(null);

export function ShellProvider({ children }: { children: ReactNode }) {
  const [sidebarOpen, setSidebarOpen] = useState(readSidebar);
  const [sidebarWidth, setWidth] = useState(readWidth);
  const [drawerOpen, setDrawerOpen] = useState(false);
  const [jumpOpen, setJumpOpen] = useState(false);
  const [settingsOpen, setOpen] = useState(false);
  const [settingsSection, setSettingsSection] = useState<string | undefined>(undefined);
  const [settingsSetup, setSettingsSetup] = useState<SetupAsk | undefined>(undefined);
  const setSettingsOpen = useCallback((open: boolean) => {
    setOpen(open);
    if (!open) {
      setSettingsSection(undefined);
      setSettingsSetup(undefined);
    }
  }, []);
  const openSettingsAt = useCallback((section: string, setup?: string) => {
    setSettingsSection(section);
    setSettingsSetup(setup === undefined ? undefined : { provider: setup });
    setOpen(true);
  }, []);

  const showSidebar = useCallback(() => {
    if (isNarrow()) {
      setDrawerOpen(true);
      return;
    }
    setSidebarOpen(true);
    writeSidebar(true);
  }, []);

  const hideSidebar = useCallback(() => {
    if (isNarrow()) {
      setDrawerOpen(false);
      return;
    }
    setSidebarOpen(false);
    writeSidebar(false);
  }, []);

  const closeDrawer = useCallback(() => setDrawerOpen(false), []);

  const setSidebarWidth = useCallback((w: number) => {
    const next = clampSidebarWidth(w);
    setWidth(next);
    writeWidth(next);
  }, []);

  const value = useMemo(
    () => ({
      sidebarOpen,
      sidebarWidth,
      setSidebarWidth,
      drawerOpen,
      jumpOpen,
      settingsOpen,
      settingsSection,
      settingsSetup,
      showSidebar,
      hideSidebar,
      closeDrawer,
      setJumpOpen,
      setSettingsOpen,
      openSettingsAt,
    }),
    [sidebarOpen, sidebarWidth, setSidebarWidth, drawerOpen, jumpOpen, settingsOpen, settingsSection, settingsSetup, showSidebar, hideSidebar, closeDrawer, setSettingsOpen, openSettingsAt],
  );
  return <ShellContext.Provider value={value}>{children}</ShellContext.Provider>;
}

export function useShell(): ShellValue {
  const v = useContext(ShellContext);
  if (!v) throw new Error("useShell must be used inside ShellProvider");
  return v;
}
