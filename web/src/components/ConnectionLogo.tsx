import { permittedLogo, platformFor, type Platform } from "../lib/connections";
import { TerminalGlyph } from "./Icons";

interface Props {
  platform: Platform;
  /** "tile" for lists like Connections; "inline" next to a name in a row. */
  variant?: "tile" | "inline";
}

/** All providers share a box. Only marks with a recorded basis replace the letters. */
export function ConnectionLogo({ platform, variant = "tile" }: Props) {
  const logo = permittedLogo(platform);
  if (logo) {
    const mark =
      logo.tone === "mono" ? (
        <span className="logo-mark logo-mask" style={{ maskImage: `url("${logo.src}")`, WebkitMaskImage: `url("${logo.src}")` }} />
      ) : logo.srcDark ? (
        // The owner's pair: the theme shows one (app.css).
        <>
          <img className="logo-mark on-light" src={logo.src} alt="" draggable={false} />
          <img className="logo-mark on-dark" src={logo.srcDark} alt="" draggable={false} />
        </>
      ) : (
        <img className="logo-mark" src={logo.src} alt="" draggable={false} />
      );
    return (
      <span className="logo" data-variant={variant} data-platform={platform.id} data-mark="logo" aria-hidden="true">
        {mark}
      </span>
    );
  }
  if (platform.glyph === "terminal") {
    return (
      <span className="logo" data-variant={variant} data-platform={platform.id} data-mark="glyph" aria-hidden="true">
        <TerminalGlyph />
      </span>
    );
  }
  return <MonogramTile letters={platform.monogram} variant={variant} platform={platform.id} />;
}

/**
 * Semper's tile with one or two letters, in its tokens: a platform's mark, or
 * the initial of a provider Semper has no platform for. Hidden from screen
 * readers: the name is next to it.
 */
export function MonogramTile({ letters, variant = "inline", platform }: { letters: string; variant?: "tile" | "inline"; platform?: string }) {
  return (
    <span className="logo" data-variant={variant} data-platform={platform} data-mark="monogram" aria-hidden="true">
      {/* The letters are drawn by CSS, so they stay out of the text and of copies. */}
      <span className="logo-monogram" data-letters={letters} data-two={letters.length > 1 || undefined} />
    </span>
  );
}

/**
 * The provider's mark next to an agent's name, so agents from different
 * providers are easy to tell apart. Every provider gets one, Grok Bot too:
 * none is the unmarked default.
 */
export function ProviderMark({ provider }: { provider: string }) {
  const platform = platformFor(provider);
  return platform ? <ConnectionLogo platform={platform} variant="inline" /> : null;
}
