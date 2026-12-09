# Browser learnings

## addons.mozilla.org

- The edit page (`/developers/addon/ogweb/edit`) is four independent sections (Describe, Images, Additional Details, Technical Details), each with its own Edit button and Save Changes; clicking a section Edit reveals its form without navigation. The Edit buttons are identical `a.button` "Edit" links in DOM order, so tag the one you want an id onto it with `browser_evaluate` first, then click by `#id` selector (verified 2026-12-09).
- Images edit: select the `png` radio for `icon_type`, then `browser_upload` to `#id_icon_upload` (icon) and `#screenshot_upload` (one file per call). Each upload is confirmed when its hidden `*_upload_hash` field reaches 32 chars; upload screenshots one at a time or the second file lands in a form row with no rendered caption box (verified 2026-12-09).
- Screenshot captions are bare textareas (`files-N-caption_en-us`) whose labels carry no text in a snapshot: take a full `browser_snapshot`, then `browser_type` by ref (first empty textarea = first screenshot). `browser_type` by CSS selector is refused ("ref required") (verified 2026-12-09).
- Additional Details traps: Contributions URL only accepts a funding URL (a repo URL fails with "URL path for GitHub Sponsors must contain /sponsors/.", and the form stays in edit mode), and Tags is a fixed checkbox list with no fit for a dev tool, so leave both empty; Homepage is a plain text field (verified 2026-12-09).
- Listing edits (icon, screenshots, details) save immediately even while version 2.0.0 shows "Awaiting Review"; no new version submission is needed (verified 2026-12-09).
- To drive this tab at all, this serve's port must be the one recorded for the project dir in `~/.ogcode/ports.json` (the hub sweeps that registry); a serve started on an ad-hoc port is invisible to the extension until the registry is corrected (verified 2026-12-09).
