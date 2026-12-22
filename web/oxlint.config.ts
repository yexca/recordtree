import { defineConfig } from 'oxlint';

interface RestrictedGlobal {
  name: string;
  message: string;
}

const noFetch: RestrictedGlobal = {
  name: 'fetch',
  message: 'Add a method to `api` in src/api/client.ts and call that, so that every request shares its error handling.',
};
const noEventSource: RestrictedGlobal = {
  name: 'EventSource',
  message: 'Follow a job with `useJobStream` of src/hooks/useJobStream.ts, the only owner of an event stream.',
};

// Also catches window.fetch, globalThis.fetch, and self.fetch.
const restrictGlobals = (...globals: RestrictedGlobal[]): ['error', { globals: RestrictedGlobal[]; checkGlobalObject: true }] => [
  'error',
  { globals, checkGlobalObject: true },
];

export default defineConfig({
  // `react` includes the rules of react-hooks. A list here replaces the default one.
  plugins: ['eslint', 'typescript', 'unicorn', 'oxc', 'react'],
  jsPlugins: ['./oxlint-plugin.js'],
  categories: { correctness: 'error' },
  options: { reportUnusedDisableDirectives: 'error' },
  rules: {
    'react/rules-of-hooks': 'error',
    'react/exhaustive-deps': 'error',
    // Pages mark a request as loading in the effect that starts it.
    'react/set-state-in-effect': 'off',
    // Mistakes the [label, value] rows of KeyValueRows for lists of elements.
    'react/jsx-key': 'off',

    'no-restricted-globals': restrictGlobals(noFetch, noEventSource),
    'recordtree/no-literal-color': 'error',
    'recordtree/explain-suppression': 'error',
  },
  overrides: [
    { files: ['src/api/client.ts'], rules: { 'no-restricted-globals': restrictGlobals(noEventSource) } },
    { files: ['src/hooks/useJobStream.ts'], rules: { 'no-restricted-globals': restrictGlobals(noFetch) } },
    { files: ['src/theme.ts'], rules: { 'recordtree/no-literal-color': 'off' } },
  ],
});
