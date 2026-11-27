# Interface Design

Use this skill when building a new user interface or reshaping an existing one: pages, components, layouts, dashboards, landing pages, forms, themes. The aim is an interface that looks designed for its subject and audience, not assembled from defaults.

## Start from the subject

Before choosing a color or a font, answer three questions from the brief and the codebase:

- What is the product, and who uses it?
- What is the one job this screen must do well?
- What does this field look like at its best? A trading tool, a children's reading app, and a legal intake form should not share a visual vocabulary.

If the brief is silent on something that changes the design (audience, tone, brand constraints), ask once, briefly, instead of guessing. If the repo already has a design language (tokens, components, a CSS framework, existing screens), that is the brief: extend it, do not restyle around it.

## Plan before you code

For anything larger than a tweak, write a short plan first and keep it brief:

- **Palette:** 4–6 named colors with roles (background, surface, text, muted, accent, danger). Name them by role, not by hue.
- **Type:** one or two typefaces with a stated role each, and a deliberate scale (for example 12 / 14 / 16 / 20 / 28 / 40).
- **Layout:** the structure of the page in a few lines, or a rough ASCII wireframe. Consider two arrangements and pick one for a stated reason.
- **Principles:** two or three sentences that settle later arguments ("dense and scannable", "calm, lots of air").

Then read the plan back and ask of each choice: is this here because it fits the subject, or because it is what comes first to mind? Replace the second kind.

## Design principles

- **Hierarchy first.** One element on each screen should be the obvious focus. Size, weight, contrast and space carry hierarchy; decoration does not.
- **Type does most of the work.** Keep body line length under about 75 characters. Set a real scale and stick to it. Limit weights. Avoid all-caps labels, tracked-out eyebrow text above headings, and a single highlighted word in every headline.
- **Space is a tool.** Pick a spacing scale (4 or 8 px base) and use only its steps. Group related things closely and separate unrelated things clearly.
- **Color with restraint.** Mostly neutrals, one accent, semantic colors only for meaning. Check text contrast (4.5:1 for body text, 3:1 for large text and UI boundaries).
- **Consistency over novelty.** Same radius, same border treatment, same shadow logic, same control heights everywhere. Define them once as tokens (CSS variables or the project's theme) and reference them.
- **Motion with purpose.** Prefer a single orchestrated entrance or a transition that explains a state change over fade-ins on everything. Respond to user actions quickly (100–200 ms). Honor `prefers-reduced-motion`.
- **Design every state.** Empty, loading, error, partial, long-content, and disabled states are part of the design, not afterthoughts. Test with a very long name and with no data.

## Avoid the template look

Unless the brief calls for them, steer away from the marks of generic generated UI:

- a centered hero over a grid of three identical cards with the same shadow
- purple-to-blue gradients, glow effects, glassmorphism everywhere
- cream background with terracotta accent, or near-black with acid green, used by reflex
- emoji or icon-in-a-circle as feature bullets
- numbered steps, dividers and badges on content that is not a sequence
- decorative meta strings ("v2 · beta · new") and trailing arrows on every link
- lorem ipsum and placeholder names such as "Acme" or "John Doe"; write realistic content

## Quality floor

Every interface you build should meet this, whatever the style:

- Responsive: works from about 360 px wide up; no horizontal scroll; touch targets at least 40 px.
- Keyboard and focus: everything operable by keyboard, visible `:focus-visible` styles, logical tab order.
- Semantics: real `button`, `a`, `label`, `nav`, `main`, and heading levels; alt text on meaningful images; form inputs tied to labels.
- Color is never the only signal; errors say what happened in text.
- Dark mode, if the project supports it, uses its own tuned palette rather than inverted colors.
- No layout shift on load; images and embeds have dimensions.

## Build, then critique

1. Build with the project's existing stack and conventions. Do not add a framework or dependency for styling unless asked.
2. Keep CSS specificity flat; prefer tokens and a few utility or component classes over one-off overrides.
3. Review what you made against the plan. If a headless browser is available (for example `npx playwright screenshot --viewport-size=390,844 <url> mobile.png`, and again at about 1280 wide), screenshot the result and `read` the image to look at it; check hierarchy, spacing, contrast, and every state you built. Otherwise reread the markup and styles for the same things and check that the page builds and loads without errors.
4. Remove one thing: the element, effect, or color that adds the least. Restraint is usually the last improvement left.

## Writing the words

Interface copy is part of the design.

- Use plain, active language that names the user's action: "Save changes", "Create project", not "Submit" or "Continue".
- Labels and headings say what a thing is, not what it does for the brand.
- Errors state what went wrong and how to fix it, without apology or blame: "Password must be at least 12 characters", not "Oops! Something went wrong."
- Empty states say what belongs here and offer the next action.
- Be consistent: one word for one concept throughout.
