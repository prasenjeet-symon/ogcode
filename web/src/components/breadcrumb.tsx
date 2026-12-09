import { A } from '@solidjs/router';
import { For, Show } from 'solid-js';

interface BreadcrumbItem {
  label: string;
  href?: string;
}

interface BreadcrumbProps {
  items: BreadcrumbItem[];
}

export default function Breadcrumb(props: BreadcrumbProps) {
  return (
    <nav class="flex items-center gap-1 text-[12px] min-w-0 overflow-x-auto whitespace-nowrap [scrollbar-width:none] [&::-webkit-scrollbar]:hidden">
      <For each={props.items}>
        {(item, i) => (
          <>
            <Show when={i() > 0}>
              <svg class="w-3 h-3 text-zinc-600 shrink-0" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="2">
                <path stroke-linecap="round" stroke-linejoin="round" d="M9 5l7 7-7 7" />
              </svg>
            </Show>
            <Show
              when={item.href}
              fallback={<span class="text-zinc-400 truncate min-w-0 max-w-[7rem] sm:max-w-[200px]">{item.label}</span>}
            >
              {/* <A> rather than an <a> with a blanket preventDefault: the old
                  handler swallowed cmd/ctrl/middle-click too, so a breadcrumb
                  could never be opened in a new tab. */}
              <A
                href={item.href!}
                class="text-zinc-500 hover:text-zinc-200 transition truncate min-w-0 max-w-[7rem] sm:max-w-[200px] pointer-coarse:inline-flex pointer-coarse:h-8 pointer-coarse:items-center focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[color:var(--accent-ring)] rounded-sm"
              >
                {item.label}
              </A>
            </Show>
          </>
        )}
      </For>
    </nav>
  );
}
