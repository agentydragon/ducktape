# Agentplane detail header review

Review only. This audit covers the four screens in the unscheduled
[`HELD_PAGE_TITLES` item](../../../../plans/task_dag.md#held_page_titles--revisit-session-thread-environment-and-identity-headers).
Each desktop and phone pair uses the same fixture and viewport. The after
images show a test-only proposal.

| Screen      | Current header                                                                         | Proposed header                                                                                                    |
| ----------- | -------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| Session     | Session status icon and editable name; the related Thread link appears when available. | Put the Sessions link before the status icon and name. Keep the related Thread in its existing slot.               |
| Thread      | Editable name, with Session status and an Inspect Session link when attached.          | Put the Authored Threads link before the entity icon and name. Keep the related Session link separate.             |
| Environment | Environment status, parent navigation, name, and lifecycle controls share the row.     | Put the Environments link before the status icon and name. Keep lifecycle controls and the overflow menu in place. |
| Identity    | Icon-only back control and the Identity name; there is no entity icon in this header.  | Put the Identities link before the name.                                                                           |

The collection link never goes between an entity's icon and its name. Compare
the header pairs at phone width before deciding whether the added label is
worth the space it takes from the entity name or its details.
