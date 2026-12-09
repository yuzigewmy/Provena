# Design System

## Visual Theme & Mood

**Scene**: A researcher at a bright desk under daylight LED lighting spending 3-hour focus blocks reading PDFs, running statistical models, and polishing Word/LaTeX manuscripts — requiring clinical readability, crisp structure, and a calm 天青 / sky-blue focal accent that feels airy without visual fatigue.

- **Color Strategy**: Sky Celadon (天青) — airy sky-tinted canvas + pure white elevated cards + 天蓝 sky-blue primary + 天青 celadon-cyan secondary accent. Brand gradients are reserved for primary CTAs, selected tabs/pills, and hero headers.
- **Brand Seed**: `oklch(0.555 0.128 234)` (sky blue, WCAG AA white text ≥ 4.5:1).
- **Brand Gradient**: `linear-gradient(135deg, oklch(0.650 0.120 214), oklch(0.555 0.135 238))` (celadon → sky).
- **Default Theme**: Light mode, with a full first-class Deep-Sea Dark mode (`data-workbench-theme="dark"`).

## Color Palette (OKLCH)

### Light Theme (`:root`)
| Token | Value | Role |
|---|---|---|
| `--bg` | `oklch(0.982 0.010 225)` | Airy sky-tinted workspace canvas (with soft radial glow) |
| `--bg-subtle` | `oklch(0.966 0.016 226)` | Sidebar rail, toolbar chrome, tab tracks |
| `--surface` | `oklch(1.000 0.000 0)` | Cards, editors, inputs, popovers |
| `--surface-elevated` | `oklch(0.980 0.010 225)` | Nested callouts, code blocks, table headers |
| `--ink` | `oklch(0.225 0.030 242)` | Primary text |
| `--ink-secondary` | `oklch(0.395 0.032 240)` | Secondary prose & labels |
| `--muted` | `oklch(0.515 0.028 236)` | Muted metadata & placeholders |
| `--primary` | `oklch(0.555 0.128 234)` | 天蓝 primary CTA, active nav indicator |
| `--primary-hover` | `oklch(0.490 0.128 238)` | Primary hover/active fill |
| `--primary-text` | `oklch(0.495 0.122 238)` | Sky-blue link/icon text |
| `--primary-soft` | `oklch(0.952 0.032 226)` | Selected row, active pill tint |
| `--primary-border` | `oklch(0.815 0.072 228)` | Active tab/card highlight border |
| `--accent` | `oklch(0.530 0.098 205)` | 天青 informational links, running badges |
| `--accent-soft` | `oklch(0.952 0.032 200)` | Info badge & subtle tint |
| `--success` / `--success-soft` | `oklch(0.505 0.115 165)` / `oklch(0.955 0.032 165)` | Ready, passed, verified states |
| `--warning` / `--warning-soft` | `oklch(0.560 0.130 70)` / `oklch(0.965 0.036 80)` | Stale, pending review, caution states |
| `--error` / `--error-soft` | `oklch(0.525 0.185 22)` / `oklch(0.960 0.028 20)` | Validation errors, conflicts, failed runs |
| `--line` | `oklch(0.912 0.018 228)` | Hairline structural borders |
| `--control-line` | `oklch(0.830 0.030 228)` | Interactive control borders |
| `--focus` | `oklch(0.620 0.135 230)` | Focus ring |

### Dark Theme (`:root[data-workbench-theme='dark']`)
| Token | Value | Role |
|---|---|---|
| `--bg` | `oklch(0.170 0.024 245)` | Deep-sea canvas |
| `--bg-subtle` | `oklch(0.198 0.027 244)` | Sidebar & topbar chrome |
| `--surface` | `oklch(0.212 0.028 244)` | Panel & card surfaces |
| `--surface-elevated` | `oklch(0.242 0.030 243)` | Table headers, code surfaces, hover fills |
| `--ink` | `oklch(0.950 0.010 230)` | Primary text |
| `--ink-secondary` | `oklch(0.825 0.016 230)` | Secondary text |
| `--muted` | `oklch(0.690 0.022 232)` | Metadata |
| `--primary` | `oklch(0.575 0.125 232)` | Sky-blue primary button fill (white text) |
| `--primary-text` | `oklch(0.790 0.108 222)` | Readable sky link/icon text on dark bg |
| `--primary-hover` | `oklch(0.635 0.128 228)` | Primary hover fill |
| `--primary-soft` | `oklch(0.285 0.052 234)` | Selected row / pill fill |
| `--accent` / `--accent-soft` | `oklch(0.775 0.100 202)` / `oklch(0.275 0.045 205)` | 天青 links & info pills |
| `--line` / `--control-line` | `oklch(0.298 0.028 244)` / `oklch(0.405 0.034 240)` | Dark hairlines |

## Typography

- **UI Sans**: `'IBM Plex Sans', 'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Noto Sans CJK SC', system-ui, -apple-system, sans-serif`
- **Monospace**: `'IBM Plex Mono', 'Cascadia Code', ui-monospace, SFMono-Regular, Menlo, Consolas, monospace`
- **Scale** (fixed `rem` product scale): `0.75rem` (caption/badge) · `0.8125rem` (dense UI/table) · `0.875rem` (body/controls) · `0.9375rem` (panel heading) · `1.125rem` (section title) · `1.375rem` (page title)
- **Numbers**: `font-variant-numeric: tabular-nums` on all stats, counts, versions, dates, and line numbers.

## Radii, Elevation & Z-Index

- **Radii**: `--radius-sm: 0.375rem` (6px), `--radius: 0.5rem` (8px controls), `--radius-md: 0.75rem` (12px panels/cards), `--radius-lg: 1rem` (16px hero headers & main cards), `--radius-pill: 999px` (pills, badges, segmented tabs, domain tabs). Never ≥32px on cards.
- **Elevation**: Hairline borders plus a soft sky-tinted card shadow (`--shadow-card`) on panel cards; `--shadow-card-hover` on interactive template cards; `--shadow-primary` under gradient CTAs and selected pills; `--shadow-popover` only on floating popovers and drawers.
- **Z-index scale**: `--z-sticky: 20`, `--z-dropdown: 40`, `--z-drawer: 60`, `--z-modal: 80`, `--z-toast: 100`. On phones (≤56rem) the sidebar drawer and its backdrop use `--z-modal` so they always stack above the copilot sheet.

## Layout Architecture

1. **Three-Pane App Shell (`100dvh` viewport)**
   - **Left Sidebar (`272px`, collapsible, celadon→sky vertical wash)**: Brand mark, primary "+ 新建项目" CTA, Active/Archived segmented scope switcher, instant search bar, compact project list with template tags & active selection state, and pinned bottom System Utilities rail (`模型连接` / `计算节点` / `工作区备份` / `本机组件`).
   - **Top Bar (`56px` sticky, frosted translucent glass)**: Decorative multi-colour meteor shower canvas behind the controls (palette `--meteor-palette`: sky / celadon / periwinkle / jade / wisteria; `pointer-events: none`, `aria-hidden`, fades out ~4.5rem below the bar, pauses on hidden tabs, hidden under `prefers-reduced-motion`, toggled by the topbar meteor button and persisted in `localStorage`), Sidebar toggle, dynamic breadcrumb (`工作台 / 项目名`), quick theme switch, `中/EN` language toggle, AI Copilot split-pane toggle (when inside a project), and Notification popover button with live unread dot.
   - **Center Main Stage (fluid, `max-width: 1200px` centered inside scroll container)**:
     - **Home / Create Mode**: Gradient hero header + pill segmented tabs + visual 21-template categorized gallery + streamlined creation card + tab switch for "对话草稿建项" & "导入项目归档 ZIP".
     - **System Utility View / Drawer**: Clicking any bottom sidebar utility opens a focused, uncluttered system settings panel with instant return to current project.
     - **Project Workspace Mode**: Compact project header strip with a soft sky wash (title, status badge, template tag, revision, quick meta) + pill-style domain tab bar (wraps on desktop, horizontally scrolls on phones; with the copilot docked only the active tab keeps its icon so all 8 tabs fit on one row) (`总览与记忆` · `自动工作流` · `稿件与排版` · `资料与文献` · `实验与市调` · `图表与成果` · `对话协同` · `项目设置`).
   - **Right AI Copilot Split Pane (`400px–440px`, optional dock on ≥1200px)**: Keeps `Conversation` live alongside manuscripts, materials, or workflows; becomes an overlay drawer below 78rem and a full-height sheet with its own close button on phones, without losing conversation state. The pane body keeps extra bottom room so the composer never sits under the floating page assistant.

## Motion

- Purposeful `150ms–200ms cubic-bezier(0.16, 1, 0.3, 1)` transitions on interactive backgrounds, border highlights, sidebar width, and drawer slides.
- Full `@media (prefers-reduced-motion: reduce)` instant fallback.
