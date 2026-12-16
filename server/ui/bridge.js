// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

/** Late-bound render to break circular imports between router/logs/pages. */
export const bridge = {
  render: async () => {},
};
