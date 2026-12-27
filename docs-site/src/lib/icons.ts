// One drawing per page, on a 48 grid. The idea is the same for all of them: the
// subject is drawn in ink, and one orange cord (class "a") does the work.
// Keyed by the slugs in nav.ts. They share the homepage's sprite style, so a
// new one needs round caps and a 3.2 stroke to sit with the others.
const icons: Record<string, string> = {
  '/intro':
    '<path d="M24 12.5C20 8.5 12.5 8 6 9V37C12.5 36 20 36.5 24 40.5C28 36.5 35.5 36 42 37V9C35.5 8 28 8.5 24 12.5Z"/><path class="a" d="M24 13V29.5"/>',
  '/install':
    '<path d="M6.5 27V37.5a4 4 0 0 0 4 4H37.5a4 4 0 0 0 4-4V27"/><path class="a" d="M24 6V30M14.5 21L24 30.5L33.5 21"/>',
  '/quick-start':
    '<path d="M5.5 11L17 23L5.5 35"/><path class="a" d="M21 31.5L28.5 39L43 14.5"/>',
  '/core-concepts':
    '<path d="M27.88 23.14A11 11 0 1 1 26.17 12.72"/><path class="a" d="M20.12 24.86A11 11 0 1 1 21.83 35.28"/>',
  '/sessions-and-modes':
    '<path d="M11 7H37a5 5 0 0 1 5 5V28a5 5 0 0 1-5 5H23L13.5 41V33H11a5 5 0 0 1-5-5V12a5 5 0 0 1 5-5Z"/><path class="a" d="M13.5 20H20C24 20 24 15 27.5 15S31 20 34.5 20"/>',
  '/background-model':
    '<path d="M41 27.5A17.5 17.5 0 1 1 22 7A13.8 13.8 0 0 0 41 27.5Z"/><path class="a" d="M30 8H41L30 18.5H41"/>',
  '/agents-and-teammates':
    '<circle cx="9.5" cy="10" r="4.2"/><circle cx="24" cy="10" r="4.2"/><circle cx="38.5" cy="10" r="4.2"/><path d="M9.5 14.2C9.5 24 20 22 22.2 30M38.5 14.2C38.5 24 28 22 25.8 30M24 14.2V24"/><path class="a" d="M24 32V42.5"/>',
  '/permissions':
    '<path d="M11 22H37a3 3 0 0 1 3 3V38a4 4 0 0 1-4 4H12a4 4 0 0 1-4-4V25a3 3 0 0 1 3-3ZM24 29.5V34.5"/><path class="a" d="M15 17V15a9 9 0 0 1 18 0V17"/>',
  '/memory-and-context':
    '<path d="M17 19.5V13.5a7 7 0 0 1 14 0V19.5M17 36.5V44M31 36.5V44"/><path d="M21.2 12.4c.5-1.5 1.5-2.2 2.8-2.2"/><path class="a" d="M24 27.5C19 19.5 7.5 18.5 7.5 26c0 7.5 11.5 8 16.5 1.5C29 19.5 40.5 18.5 40.5 26c0 7.5-11.5 8-16.5 1.5L19.5 38M24 27.5L28.5 38"/>',
  '/search-and-skills':
    '<path d="M17.5 5V13.5M30.5 5V13.5M11.5 13.5H36.5V20a12.5 12.5 0 0 1-25 0Z"/><path class="a" d="M24 32.5V35C24 43.5 34 43.5 34 37.5S43.5 31.5 43.5 40"/>',
  '/rich-results':
    '<path d="M7 7V37a4 4 0 0 0 4 4H42"/><path class="a" d="M14 31C21 31 21 14 27 14S32 25 41 10"/>',
  '/desktop-app':
    '<path d="M8.5 8.5H39.5a4 4 0 0 1 4 4V35.5a4 4 0 0 1-4 4H8.5a4 4 0 0 1-4-4V12.5a4 4 0 0 1 4-4ZM4.5 17.5H43.5"/><path class="a" d="M14 25.5H34M14 31H27"/>',
  '/deployment':
    '<path d="M11 7H37a4 4 0 0 1 4 4V15a4 4 0 0 1-4 4H11a4 4 0 0 1-4-4V11a4 4 0 0 1 4-4ZM11 23H37a4 4 0 0 1 4 4V31a4 4 0 0 1-4 4H11a4 4 0 0 1-4-4V27a4 4 0 0 1 4-4ZM14 13H15M14 29H15"/><path class="a" d="M24 35V38.5C24 43 29 43 32 43H43"/>',
  '/privacy':
    '<path d="M11 29.5L7.5 35M19 33.5L17.5 40M29 33.5L30.5 40M37 29.5L40.5 35"/><path class="a" d="M4.5 19.5C13 35.5 35 35.5 43.5 19.5"/>',
};

/** Inner SVG markup for a page's icon, or undefined. */
export const iconFor = (slug: string): string | undefined => icons[slug];
