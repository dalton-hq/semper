import black from "../../../assets/brand/semper-wordmark.svg?no-inline";
import white from "../../../assets/brand/semper-wordmark-white.svg?no-inline";

// The logo is the name, and its S is the mark of the app icon (DESIGN 8.1,
// DECISIONS 400): black or white, never redrawn or restyled. At least 56 px wide.
// Files of their own, not in the code: the tests see whose images the app ships.
// The art is 481.41 by 141 (tools/brand).
const RATIO = 141 / 481.41;

export function Wordmark({ width = 78 }: { width?: number }) {
  const w = Math.max(56, width);
  return (
    <picture className="wordmark">
      <source srcSet={white} media="(prefers-color-scheme: dark)" />
      <img src={black} alt="Semper" width={w} height={Math.round(w * RATIO)} />
    </picture>
  );
}
