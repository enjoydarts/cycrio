<script lang="ts">
  import { untrack } from 'svelte';
  import SectionSettings from '../src/routes/settings/[section]/+page.svelte';
  import {
    provideAppSession,
    type AppSession,
  } from '../src/lib/app-context.ts';
  import { subscription } from '../src/lib/subscriptions-fixtures.ts';
  import { installAPI } from './synthetic-api.ts';

  let { mode }: { mode: string } = $props();
  let scope = $state(1);
  untrack(() => installAPI(mode, subscription()));
  provideAppSession({
    get user() {
      return {
        id: `10000000-0000-4000-8000-00000000000${scope}`,
        role: 'user',
      };
    },
    get scope() {
      return scope;
    },
    token: async () => 'synthetic',
    onDenied: () => {
      throw new Error('Unexpected synthetic access denial');
    },
  } as AppSession);
  window.browserTest.switchAPITokenOwner = () => {
    window.browserTest.ownerGeneration = ++scope;
  };
</script>

<main>
  <SectionSettings />
</main>
