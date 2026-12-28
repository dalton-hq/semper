import { useEffect, useRef, type KeyboardEvent, type MouseEvent } from "react";
import { SIDEBAR_WIDTH } from "../lib/shell";

const STEP = 16;

interface Props {
  width: number;
  onWidth: (w: number) => void;
}

/**
 * The sidebar's right edge: drag it to make the sidebar wider or narrower,
 * or focus it and use the arrow keys. A double-click puts it back.
 */
export function SidebarEdge({ width, onWidth }: Props) {
  // Where the drag started: the pointer's x and the width then.
  const drag = useRef<{ x: number; width: number } | null>(null);
  const onWidthRef = useRef(onWidth);
  onWidthRef.current = onWidth;

  useEffect(() => {
    const move = (e: globalThis.MouseEvent) => {
      if (drag.current) onWidthRef.current(drag.current.width + e.clientX - drag.current.x);
    };
    const up = () => {
      if (!drag.current) return;
      drag.current = null;
      document.documentElement.removeAttribute("data-resizing");
    };
    window.addEventListener("mousemove", move);
    window.addEventListener("mouseup", up);
    return () => {
      window.removeEventListener("mousemove", move);
      window.removeEventListener("mouseup", up);
    };
  }, []);

  const onMouseDown = (e: MouseEvent) => {
    if (e.button !== 0) return;
    e.preventDefault();
    drag.current = { x: e.clientX, width };
    // Keeps the resize cursor and stops text from being selected while dragging.
    document.documentElement.setAttribute("data-resizing", "");
  };

  const onKeyDown = (e: KeyboardEvent) => {
    const next =
      e.key === "ArrowRight" ? width + STEP : e.key === "ArrowLeft" ? width - STEP : e.key === "Home" ? SIDEBAR_WIDTH.min : e.key === "End" ? SIDEBAR_WIDTH.max : undefined;
    if (next === undefined) return;
    e.preventDefault();
    onWidth(next);
  };

  return (
    <div
      className="sb-edge"
      role="separator"
      aria-label="Resize the sidebar"
      aria-orientation="vertical"
      aria-valuenow={width}
      aria-valuemin={SIDEBAR_WIDTH.min}
      aria-valuemax={SIDEBAR_WIDTH.max}
      tabIndex={0}
      title="Drag to resize. Double-click to reset."
      onMouseDown={onMouseDown}
      onKeyDown={onKeyDown}
      onDoubleClick={() => onWidth(SIDEBAR_WIDTH.initial)}
    />
  );
}
