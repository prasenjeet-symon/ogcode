# Ogweb: Chrome Web Store submission kit

Everything to paste into the CWS developer dashboard. Public copy: keep the no-em-dash
rule. After every code change to the extension, bump `version` in `manifest.json`,
then `make extension-zip` and upload the zip it prints.

## Store listing

| field | value |
|---|---|
| Name | ogweb |
| Short description (manifest, 102 chars) | Drive your Chrome tabs from ogcode through the local ogcode hub, limited to tabs you explicitly allow. |
| Category | Developer Tools |
| Language | English |
| Icon | 128x128 (store icon), generated from `docs/media/logo.png` into `icons/` |
| Screenshots | 1280x800 (or 640x400), 1 to 5. Shipped set: `cws-listing/ogweb-hero-1280x800.png` (hub status and one card per project) and `cws-listing/ogweb-projects-1280x800.png` (an expanded card: tabs ticked, `driving` marker). Both are rendered from the real panel by `sh .ogcode/scripts/cws-shots/shoot.sh`; re-run it after any panel change instead of hand-cropping a screenshot. |

Detailed description (listing body):

> ogweb connects ogcode running on your own machine to your real Chrome tabs, so
> an agent can see a page the way you see it: logged in, cookies included, no
> separate automation browser. One local hub multiplexes every ogcode project on
> the machine behind a single socket. Nothing happens without you: expand a
> project's card in the side panel and tick **allow** on each tab that project may
> share. The allowlist is checked again on every single operation, per project, so
> unticking a tab locks that agent out immediately.
>
> When the agent works on a granted tab, Chrome shows its own banner that the tab
> is being debugged, and the side panel always shows the live connection state, one
> card per project and the current allowlist. The extension talks to exactly one
> destination, the ogcode hub on this computer, and never sends anything anywhere
> else: the hub accepts only loopback peers and the extension's own origin. No
> analytics, no accounts, nothing stored beyond the hub coordinates, the per-tab
> allowlist and a few capture settings.
>
> Requires ogcode running locally. Start it once (it brings the hub up), open the
> panel from the toolbar icon, and grant the tabs to share in each project's card.

## What's new in 2.2.0

Hub hardening. The connection between the extension and every local ogcode project is more robust: stale or mismatched hub answers are refused instead of silently trusted, a revoked tab grant now cancels work that was still queued for that tab, screenshots and device emulation in Firefox report their limits honestly instead of claiming success, and a hub left over from an older ogcode is restarted automatically instead of leaving the panel stuck on unreachable. No listing, permission or pairing change: if 2.1.0 worked for you, 2.2.0 needs nothing ticked again.

Requires ogcode with the hub (the current release). Update ogcode before this extension.

## What's new in 2.1.0

Downloads without the save picker. The agent can now start a download in the
browser (`browser_download`): with `saveAs:false` Chrome never shows the
"Ask where to save" prompt, the file lands in the Downloads folder, and the
agent learns the exact path it landed at. An opt-in interceptor can take a
download a page started and re-download it picker-free to a chosen name;
by default the extension only hides the downloads shelf UI so page downloads
complete quietly. A dangerous-file warning is reported, never auto-accepted.

File upload in Firefox. Firefox has no `DOM.setFileInputFiles`, so the
Firefox build now fetches the chosen files' bytes from the ogcode native
host and assigns them in-page; uploads that previously refused now work.

Requires ogcode with the hub and the downloads op (the current release).
Update ogcode before this extension.

## What's new in 2.0.0

> One hub for every project on your machine. ogcode now runs a local hub on
> 127.0.0.1:7800 and this extension connects to it once, so each running project
> shows up as its own card with its own tab allowlist. No pair token to paste:
> the extension asks the ogcode app for the hub's port and key, and Re-pair reads
> them again after `ogcode hub rotate-key`.
>
> - Grants are per project. Ticking a tab on one card never authorizes another
>   project, and Revoke all clears only that project's ticks.
> - The toolbar badge counts the tabs you have shared, across projects.
> - Tab grants reset once on this update; tick the tabs again in their cards.
>
> Requires ogcode with the hub (the current release). Update ogcode before this
> extension: the previous direct pairing is gone.

## Single purpose

Bridge the local ogcode hub to Chrome tabs the user has explicitly allowed, so the agent of each local project can view and drive only its own granted tabs.

## Permission justifications (dashboard "Why do you need this" fields)

**debugger**: Used to attach Chrome's remote debugger to tabs the user has explicitly
allowed in the extension's side panel, so the ogcode agent can take page
snapshots, capture screenshots, and record network and console activity on those tabs
only. Every operation re-checks the user's allowlist, and Chrome's own "started
debugging" banner stays visible while attached, so the user always sees when a tab is
being driven. The extension never attaches to a tab the user has not ticked.

**tabs**: The side panel lists the open tabs so the user can grant or revoke access per
tab by URL and title. Tab identities are also required to refuse operations that
reference a tab id that no longer exists, so a recycled tab can never be acted on.

**storage**: Persists three small values locally: the local hub's address and key
(learned from the ogcode app), the per-project per-tab allowlist, and capture
settings. Nothing else is stored; no data is synced.

**nativeMessaging**: Lets the extension talk to our own locally installed native
messaging host (`com.ogcode`, registered with the ogcode app) to receive the local
hub's loopback port and key, without copy-paste. The exchange happens only with
that one host on the user's own machine and carries no page data.

**alarms**: A one-minute repeating alarm revives the hub connection after Chrome suspends
an idle service worker, so the extension reconnects on its own instead of waiting for
the user to reopen the side panel. The alarm carries no data and runs no work when the
socket is already up.

**downloads**: Lets the ogcode agent start a download in the user's browser on the
user's instruction (`browser_download`), with `saveAs:false` so Chrome never shows
a save picker, and lets the extension learn the absolute path, state and size of
the file it landed at. Filenames are restricted to paths relative to the user's
Downloads directory; absolute paths and `..` are refused. The opt-in page-download
interceptor cancels a matching page-started download and re-downloads the same URL
picker-free. New in 2.1.0.

**downloads.ui**: Hides the Chrome downloads shelf/badge UI (`setUiOptions`) so
downloads the agent starts, and page downloads it tracks, complete quietly instead
of popping the shelf over the user's browsing. The Downloads page itself is
unaffected. New in 2.1.0.

**sidePanel**: The hub status, one card per project and the tab allowlist live in a side
panel, which is the extension's only user interface.

**Host permissions**: none requested. The extension performs no cross-origin requests:
its WebSocket dials only the loopback ogcode hub, and all page access goes through
chrome.debugger.

## Data use disclosures

- **Collected**: Website content (snapshots, page content, screenshots, network and
  console entries), taken only from user-granted tabs and only while the user keeps
  the tab allowlisted.
- **Purpose**: Communicating with the user; the data is handed to the ogcode agent the
  user is running, on the user's own machine.
- **Off-device transmission**: Only over the WebSocket to the local ogcode hub on
  this computer. Never to the publisher, never to third parties.
- **Sold / used for ads / shared**: No.

Privacy policy URL: https://ogcode.in/docs/privacy/

## Review notes (dashboard "Notes for reviewers")

> ogweb is the companion extension of ogcode, a locally-run coding agent. To
> reproduce: run the ogcode binary in a project directory (it serves on a localhost
> port and brings up the ogcode hub on 127.0.0.1:7800), open the side panel, and tick
> **allow** on a tab in that project's card. The extension gets the hub's port and
> key from the ogcode native messaging host; there is no token to paste. The agent
> can then run snapshot/click/screenshot ops on that tab through a
> `chrome.debugger` CDP session; Chrome's debugger banner is expected and is part of
> the design.
> Everything is local: the WebSocket dials only the loopback hub, ops only act on
> tabs allowlisted for the project that sent them, and the allowlist is re-checked
> per operation. One project's grant never authorizes another project. The
> "debugger" permission is used for page capture on granted tabs only; there are no
> content scripts and the extension makes no cross-origin requests. A demo video is
> available on request.

## Pre-upload checklist

0. Ship the server first when the extension needs it. 2.0.0 is hub-only: the
   native host must answer `{"type":"hub"}` and `ogcode hub` must exist. Cut the
   ogcode release (HOWTO "Cut a release"), confirm `ogcode hub status` prints a port
   on the released binary, then update the extension. An installed 2.0.0 against an
   older app says "hub unavailable" and cannot drive anything.
1. Bump `version` in `browser-extension/manifest.json` (the store rejects a repeated
   version). Leave `manifest_version`, `permissions` and `minimum_chrome_version`
   alone in an update unless the change is intentional: a new `chrome.*` API or
   permission adds review time.
2. Run the three vm harnesses: `cd browser-extension && node pipeline.test.js &&
   node native_pair.test.js && node sidepanel.test.js` (HOWTO "Verify a
   browser-extension change").
3. `make extension-zip` and check the printed listing shows the manifest at the zip
   root and carries no `*.test.js` file.
4. Rewrite `## What's new in X.Y.Z` above with the dashboard text, and re-run
   `sh .ogcode/scripts/cws-shots/shoot.sh` plus `cd cws-listing && python3
   make_promos.py` when the panel changed.
5. Live install check (unchanged): chrome://extensions, reload the unpacked
   extension, let it find the hub, grant a tab in a project card, run navigate +
   snapshot + click + screenshot, and confirm no op needs host access. If one does,
   re-add the narrowest host permission that covers it, never `<all_urls>`.
6. Account: one-time $5 developer registration at the Chrome Web Store dashboard
   (unlisted or public both work; a fresh publisher account is reviewed before its
   first item goes live).
7. Fill in the listing fields above, the single purpose, the permission justification
   texts, the data-use answers (Website content: collected, not shared, not off
   device except to the user's own server), the privacy policy URL and the What's
   new text.
8. Upload the zip. `chrome.debugger` extensions draw extra scrutiny and may take
   longer than the usual review; if the review stalls, reply to the review email with
   the demo video and the review notes text.
9. After approval, publish; every later update reuses this file plus a version bump.

## Rollback

A published version cannot be withdrawn without unpublishing the item, and
unpublishing does not remove it from browsers that installed it. Recover by
shipping the next patch version (`X.Y.Z+1`, or `X.Y.Z.1` if the bump is small) built
from the previous tag on a clean worktree: `git checkout <prev-tag> -- browser-extension`,
bump `version` in `manifest.json` to `X.Y.Z+1`, then `make extension-zip` and upload
that. Say in the listing's What's new that the update only restores the earlier
behaviour.