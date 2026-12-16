# Outelier product documentation design

## Goal

Make the public site useful to someone choosing or using an Outelier CLI. Every product gets a full documentation section with its own landing page and local navigation. Visitors should not have to understand the repository layout, contributor tooling, or the site technology to find what they need.

## Approaches

- **Product-first (chosen):** Keep each tool's workflows and reference together. Use shared pages for suite-wide topics and the homepage to help people choose a tool.
- **Pipeline-first:** Organize the whole site by validation, releases, packaging, and publication. This explains how the tools fit together, but makes independent adoption harder to see. Use the pipeline as a short orientation on Home and Getting Started, not as the navigation model.

## Navigation and routes

- `/` — Outelier homepage. Lead with the outcomes each tool helps achieve. Root landing links point to Getting Started, the Outflow and Outrelease product sections, and References.
- `/getting-started` — Choose a tool and take the first verified steps. `/getting-started/installation` covers available installation channels; `/getting-started/workflow` explains how the tools can be used together. Link to individual product docs for tool-specific steps.
- `/outflow`, `/outrelease` — First-class product landing pages and separate local product menus. Each landing page explains the tool's purpose, its inputs and outputs, its place alongside existing tools, its availability, and where to go next. Outrelease owns build and publication. The header mobile drawer switches sections on mobile.
- `/references` — Shared configuration, CLI conventions, distribution and verification, and a concise public explanation of how the tools fit together. Shared pages are `/references/architecture`, `/references/repositories`, `/references/distribution`, `/references/configuration`, and `/references/cli-contract`; they are secondary paths, not the primary way to find a tool.

The canonical public documentation URL is `https://outelier.dev`, served at the site root `/`. The repository is `outelier/documentation` (`https://github.com/outelier/documentation`). Authored links are root-relative.

Navigation uses stock Docus without component overrides. The desktop section tab bar shows separate named tabs — Getting Started, Outflow, Outrelease, References — with no aggregate Products menu. On mobile, the header drawer switches between these sections, and the local product menu accesses that product's pages. Titles, page order, next/previous links, and search labels make the product context clear.

## Page map

| Section | Pages in addition to the product overview |
| --- | --- |
| **Outflow** | Setup and validation (`setup`), Run on Staged (`run-on-staged`), including verified transaction recovery (`run-on-staged#recovery`), Git hook management (`hooks`), Run hooks manually (`run-hooks`), Configuration (`configuration`), CLI reference (`cli`), Troubleshooting (`troubleshooting`). |
| **Outrelease** | Plan a release (`plan`), Versions and prereleases (`versions`), Changelogs (`changelogs`), Release and history (`release`), Build and targets (`build`), Publish and delivery (`publish`), Recover a release (`recovery`), Release metadata (`metadata`), Configuration (`configuration`), CLI reference (`cli`), Troubleshooting (`troubleshooting`). |

Publish substantive conceptual pages for tools in development, not empty Quickstarts, unsupported commands, or a placeholder page per proposed flag. Describe the concepts as intended behavior when implementation is not verified, and make availability visible at the point where a reader would otherwise expect to install or run something. Outflow and Outrelease verified behavior may be documented without claiming a public binary release or recommending live hook activation before recovery and approval.

## Content

- Guides are action-oriented: outcome, prerequisites, steps when runnable, how to confirm the result, and a specific next link. References are lookup-oriented: syntax or field, accepted values, defaults, output, mistakes, and links to guides. Put shared behavior in one canonical reference and link to it.
- Authoring is Markdown under `content/` using standard Docus conventions, with the Docus content renderer and search. The site keeps the Docus/Nuxt module configuration, the pnpm workspace and frozen lockfile, and the GitHub Pages publishing contract for the custom domain at the site root. Verify currently supported stable versions of the site's dependencies, runtime, package manager, and Actions against upstream documentation and release metadata, and use the supported APIs for the selected versions.
- Publish the routes above at the `https://outelier.dev` root `/`, with canonical URLs and root-relative links.
- Keep Outelier contributor material (plans, test gates, CI internals, implementation details) in `core/docs/`, not in the public content or navigation. Keep the root `outelier.md`, relevant existing Core maintainer docs, and all affected execution plans in `docs/superpowers/plans/` aligned with this page map. No publication or deployment is in scope.

## Implementation and checks

Authoring stays simple: Markdown under `content/` using standard Docus conventions, with product pages using the Docus content renderer and search. Docus generates `/robots.txt` and `/sitemap.xml` natively at the site root; both stay enabled and are never hand-maintained, and the sitemap covers the product and `/references` sections.

- A visitor can reach Outflow and Outrelease from their own header tabs and browse several substantive pages in the local product menu without navigating through another product. On mobile, the header drawer switches sections and the local product menu accesses pages.
- Publish only substantive product and shared pages, with no sample-theme pages, placeholder navigation, misleading installation snippets, or unpublished feature claims. The `/references` section resolves.
- Use stock Docus without component overrides: separate named section tabs, the header mobile drawer for switching sections, and the local product menu for that product's pages. No custom layout components and no aggregate Products menu are used.
- CI runs frozen install and `pnpm exec nuxt generate`. Artifact upload and protected deployment run only on default-branch pushes. A one-time reviewer inspects the generated output locally: pages, links, navigation, search, canonical and Open Graph URLs at the `https://outelier.dev` root, and generated `/robots.txt` and `/sitemap.xml`.
