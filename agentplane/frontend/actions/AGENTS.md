@README.md

## Action presentation conventions

- Actions side pane: each visible text adds distinct information. Caller's intent in the title, the
  custom Action label for operation and target, only additional arguments in the expanded preview;
  never repeat a label or target the heading already states.
- A custom Action label replaces the technical `group / name` identity in the pane and details
  header. Use a readable phrase ("List pods in namespace tofu-controller"); fixture titles and
  accessible names must not reintroduce identifiers like `pods_list_in_namespace`.
- Use the collapsed row's content and background for disclosure, with a separate right-arrow link
  for full review. A resource link in the row remains independently focusable and clickable.
- A card without inline Approve and Deny can give a short target and intent summary. Put the
  information needed to decide in the fuller review, including the opened preview when it offers
  decision buttons.
- No disclosure when opening would add nothing: if the closed card has the whole preview, declare
  `compactCardExpands` false for that invocation (`expandsForRejectedArguments`) and drop the
  `pane.opened` slot. The link to full details remains available.
- A command is always highlighted shell: `ShellCommandSummary` on the compact card's collapsed row, cut
  off after three lines; `ShellCommandView` in the opened preview and the full card, which hold all
  of it. Never a bare `<Code>` of a command.
- Never render a lone Approve or Deny: use the shared `ActionDecisionButtons` (green/check Approve,
  red/cross Deny).
- Command-running Actions (SSH, Pod and sandbox exec) read alike: the label is "Run command on/in
  <target>", the pane never repeats the target, and the settings that change how it runs are one
  line of `ShellCommandView` notes built by a `schemas/` helper that the notification text shares.
- Follow the [compact card guarantee](../SPEC.md#action-previews): show what the Action does,
  what it acts on, and the few arguments most likely to change the decision, such as a search query.
  Keep refs and commitishes, label or field selectors, filters, pagination, limits, and page
  sizes in full details. Use an ellipsis to keep long values such as queries, paths, and titles
  short when needed. Reuse shared truncation helpers where they exist, such as the three-line
  `ShellCommandSummary`. The operator can always open full details for the exact arguments and
  complete values. Notification text that offers Approve and Deny follows the same guarantee, with the
  same omissions and shortened values.
- Test each argument from the operator's side: if the card left it out and they approved, would they
  feel surprised or misled, or have approved something they didn't mean to? Would knowing it have
  changed their decision? Only then does it go on the compact card or in the notification text.
  Pagination and limits fail the test: whether an agent reads page 27 with limit 50 of an inbox does
  not matter; that it reads the inbox does, and maybe its search query. Field filters usually fail it,
  and so do most arguments that only shape how the output is presented, such as output format or
  sort order.
- Keep inline Approve and Deny on reads that already support inline decisions when details are
  omitted or shortened. Require fuller review if the target or a material effect is unclear for
  another reason, or if the arguments are unknown or unsupported.
- Low-risk details can stay under disclosure. An unsent Gmail draft can be decided on the
  collapsed card when its subject, recipients, and any reply thread are visible. The full body
  remains available on expansion.

## Native RPC renderers

- One small renderer per Action, typed on its request and response messages: `rpcRead` or `rpcCall`
  with the method descriptor, and one typed notification function per RPC. Write each card and
  notification as plain text for that Action. No shared formatter that picks fields by name, infers
  display from field types, or glues looked-up strings onto a title table. An Action without a
  known schema falls back to the recorded-JSON view.
- Show an enum as its raw value name from the generated enum (`ReadinessState[state]` gives
  `READY`). Where an app page already labels the same field, reuse that label so the card matches
  the page. Never turn value names into words (`NOT_READY` to "Not ready").
- Custom renderers only need to handle fresh calls. After a proto or renderer change, older Action
  requests may fall back to recorded JSON. That is fine: add no compatibility code for them.
