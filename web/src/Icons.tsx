const paths = {
  box: "m3 7 9-5 9 5v10l-9 5-9-5z M3 7l9 5 9-5 M12 12v10 M7.5 4.5l9 5",
  route: "M4 7h11a4 4 0 0 1 0 8H9 M7 3 3 7l4 4 M9 15l4-4 M9 15l4 4",
  duplicate: "M8 8h12v13H8z M16 8V3H3v13h5",
  unplug:
    "m8 13 5-5 3 3-5 5z M6 18l3-3 M14 7l2-2 M17 10l2-2 M3 21l2-2 M20 3l1-1",
  play: "m7 4 13 8-13 8z",
  stack: "m3 8 9-5 9 5-9 5z M3 12l9 5 9-5 M3 16l9 5 9-5",
  pulse: "M2 12h5l3-8 4 16 3-8h5",
  clock: "M12 3a9 9 0 1 0 .1 0 M12 7v6l4 2",
  check: "m5 12 4 4L19 6",
  store: "M3 10l2-6h14l2 6 M3 10h18 M5 10v10h14V10 M9 20v-6h5v6",
  truck:
    "M2 6h12v11H2z M14 10h4l4 4v3h-8 M6 17a2 2 0 1 0 .1 0 M18 17a2 2 0 1 0 .1 0",
  code: "m8 7-5 5 5 5 M16 7l5 5-5 5 M14 4l-4 16",
  feed: "M8 6h13 M8 12h13 M8 18h13 M3 6h1 M3 12h1 M3 18h1",
  warning: "m12 3 10 18H2z M12 9v5 M12 17h.01",
  tag: "M3 3h8l10 10-8 8L3 11z M7 7h.01",
  refresh: "M20 9a8 8 0 1 0 .2 6 M20 3v6h-6",
} as const;

export function Icon({
  name,
  size = 18,
}: {
  name: keyof typeof paths;
  size?: number;
}) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.7"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d={paths[name]} />
    </svg>
  );
}
