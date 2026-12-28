// The one Node call a test makes: app.test.ts reads app.css from disk, since
// the tests stub every stylesheet but tokens.css (vite.config.ts). The web
// app has no Node types, and needs none but this.
declare module "node:fs" {
  export function readFileSync(path: string, encoding: "utf8"): string;
}
