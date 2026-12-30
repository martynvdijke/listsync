<template>
  <SettingsSection
    title="About ListSync"
    description="Resources and project information"
    :icon="InfoIcon"
  >
    <div class="grid grid-cols-1 gap-2 sm:grid-cols-3">
      <a
        href="https://github.com/martynvdijke/listsync"
        target="_blank"
        rel="noopener noreferrer"
        class="flex items-center justify-between gap-2 rounded-lg border border-purple-500/20 bg-purple-500/5 p-3 text-sm font-medium text-foreground transition-colors hover:border-purple-400/40 hover:bg-purple-500/10"
      >
        <span class="flex items-center gap-2">
          <GithubIcon class="h-4 w-4 text-purple-300" />
          GitHub
        </span>
        <ExternalLinkIcon class="h-3.5 w-3.5 text-muted-foreground" />
      </a>

      <a
        href="https://github.com/martynvdijke/listsync/issues"
        target="_blank"
        rel="noopener noreferrer"
        class="flex items-center justify-between gap-2 rounded-lg border border-purple-500/20 bg-purple-500/5 p-3 text-sm font-medium text-foreground transition-colors hover:border-purple-400/40 hover:bg-purple-500/10"
      >
        <span class="flex items-center gap-2">
          <BugIcon class="h-4 w-4 text-purple-300" />
          Report an issue
        </span>
        <ExternalLinkIcon class="h-3.5 w-3.5 text-muted-foreground" />
      </a>

      <a
        href="https://github.com/martynvdijke/listsync/tree/main/docs"
        target="_blank"
        rel="noopener noreferrer"
        class="flex items-center justify-between gap-2 rounded-lg border border-purple-500/20 bg-purple-500/5 p-3 text-sm font-medium text-foreground transition-colors hover:border-purple-400/40 hover:bg-purple-500/10"
      >
        <span class="flex items-center gap-2">
          <BookOpenIcon class="h-4 w-4 text-purple-300" />
          Documentation
        </span>
        <ExternalLinkIcon class="h-3.5 w-3.5 text-muted-foreground" />
      </a>
    </div>

    <p class="text-sm text-muted-foreground">
      ListSync is an open-source project for syncing watchlists across platforms.
      Built with Nuxt, Vue, Go, and Tailwind CSS. MIT licensed.
    </p>
  </SettingsSection>
</template>

<script setup lang="ts">
import {
  Info as InfoIcon,
  Github as GithubIcon,
  BookOpen as BookOpenIcon,
  Bug as BugIcon,
  ExternalLink as ExternalLinkIcon,
} from 'lucide-vue-next'
</script>
