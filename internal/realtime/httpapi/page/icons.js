// Line drawings of 24 by 24, made for this page.
const PATHS = {
  home: 'M4 11l8-7 8 7M6 10v10h12V10M10 20v-5h4v5',
  bag: 'M5 8h14l-1 12H6zM9 8V7a3 3 0 0 1 6 0v1',
  receipt: 'M6 3h12v18l-3-2-3 2-3-2-3 2zM9 8h6M9 12h6',
  store: 'M4 9l2-5h12l2 5M4 9v1a2.7 2.7 0 0 0 5.3 0 2.7 2.7 0 0 0 5.4 0 2.7 2.7 0 0 0 5.3 0V9M6 13v7h12v-7',
  pot: 'M5 11h14v6a3 3 0 0 1-3 3H8a3 3 0 0 1-3-3zM3 11h18M9 7V4m6 3V4',
  scooter: 'M8.5 17a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0M20.5 17a2.5 2.5 0 1 1-5 0 2.5 2.5 0 0 1 5 0M8.5 17h6c0-3 2-5 4-4.5L16 5h-3M4 13c1.5-3 6-3 7.5 0',
  check: 'M5 13l4.5 4.5L19 7',
  burger: 'M4 10a8 6 0 0 1 16 0zM3 14h18M5 18h14a1 1 0 0 0 1-1H4a1 1 0 0 0 1 1M9 7.5h.01M13 6.5h.01',
  fries: 'M6 11h12l-1.5 9h-9zM8 11L7 4m4 7V3m4 8l1-7M9 15h6',
  drink: 'M6 8h12l-1.5 12h-9zM5 8h14M12 8l2-5h3',
  shake: 'M7 10h10l-1.5 10h-7zM6 10a6 4 0 0 1 12 0M12 6l2-4',
  pizza: 'M12 21L4 7a16 16 0 0 1 16 0zM5.5 9.5a15 15 0 0 1 13 0M10 12h.01M14 13h.01M12 16h.01',
  plate: 'M12 20a8 8 0 1 0 0-16 8 8 0 0 0 0 16M12 16a4 4 0 1 0 0-8 4 4 0 0 0 0 8',
  back: 'M15 5l-7 7 7 7',
  locate: 'M12 17a5 5 0 1 0 0-10 5 5 0 0 0 0 10M12 2v5m0 10v5M2 12h5m10 0h5',
};

export const icon = (name) => `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="${PATHS[name]}"/></svg>`;

const KINDS = [
  [/burger|hamb/i, 'burger'],
  [/fries|batata/i, 'fries'],
  [/shake/i, 'shake'],
  [/soda|drink|juice|suco|refri|água/i, 'drink'],
  [/pizza/i, 'pizza'],
];

// The drawing that fits the name of a dish or of a restaurant.
export const foodIcon = (name) => icon(KINDS.find(([words]) => words.test(name))?.[1] ?? 'plate');
