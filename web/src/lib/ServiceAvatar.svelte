<script lang="ts">
  import BrandIcon from './BrandIcon.svelte';
  let {
    name,
    subscriptionId,
    logoDomain,
  }: {
    name: string;
    subscriptionId?: string;
    logoDomain?: string | null;
  } = $props();
</script>

<BrandIcon {name} {subscriptionId} {logoDomain} />
