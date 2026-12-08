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
| Screenshots | 1280x800 (or 640x400), 1 to 5. Suggested set: (1) the side panel with hub status and one project card per running project, (2) an ogcode session running a browser op on a granted tab, (3) the same page showing the yellow debugger banner with a caption: "Chrome always shows you when a tab is debugged". |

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

1. Bump `version` in `browser-extension/manifest.json` (the store rejects a repeated
   version).
2. Verify the removed `<all_urls>` on a live install once: chrome://extensions,
   reload the unpacked extension, let it find the hub, grant a tab in a project card,
   run navigate + snapshot + click + screenshot, and confirm all pass and that no op
   needs host access. If anything does, re-add the narrowest host permission that
   covers it, never `<all_urls>`.
3. `make extension-zip` and check the printed listing shows the manifest at the zip
   root.
4. Account: one-time $5 developer registration at the Chrome Web Store dashboard
   (unlisted or public both work; a fresh publisher account is reviewed before its
   first item goes live).
5. Fill in the listing fields above, the single purpose, the four justification
   texts, the data-use answers (Website content: collected, not shared, not off
   device except to the user's own server), and the privacy policy URL.
6. Upload the zip. `chrome.debugger` extensions draw extra scrutiny and may take
   longer than the usual review; if the review stalls, reply to the review email with
   the demo video and the review notes text.
7. After approval, publish; every later update reuses this file plus a version bump.