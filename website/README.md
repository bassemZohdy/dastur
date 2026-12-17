# Dastur website

The landing page (`src/landing.html`) and the documentation, which is rendered from the markdown already in this repository (see `DOCS` in `build.mjs`). Nothing is copied by hand, so the site cannot drift from the docs.

```bash
cd website
npm install
npm run build      # writes dist/
npm run preview    # local Cloudflare Pages emulation
```

## Publishing on Cloudflare Pages

1. Cloudflare dashboard, Workers & Pages, create a Pages project named `dastur` (direct upload; `wrangler.toml` already names it).
2. Add the repository secrets `CLOUDFLARE_API_TOKEN` (Account, Cloudflare Pages, Edit) and `CLOUDFLARE_ACCOUNT_ID`. `.github/workflows/website.yml` then deploys on every push to `main` that touches the site or the docs.
3. Add `dastur.dev` as a Custom domain on the Pages project. If the zone is on Cloudflare, DNS is set up for you; otherwise add the nameservers Cloudflare gives you at the registrar.
4. Optional: redirect `www.dastur.dev` to `dastur.dev` with a Bulk Redirect or a Redirect Rule.

Security headers and the strict content security policy are in `public/_headers`. The pages use no inline script or style, so keep it that way.

Note: `HANDOFF.md` records that `dastur.dev` belonged to someone else on 2026-12-16. Confirm you control the domain before step 3.
