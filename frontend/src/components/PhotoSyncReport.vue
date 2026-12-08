<script setup lang="ts">
import { computed } from 'vue'
import { Progress } from '@/components/ui/progress'
import type { PhotoSyncProgress } from '../../bindings/app/core/models'

const props = defineProps<{ progress: PhotoSyncProgress }>()

const titles: Record<string, string> = {
  scanning: '正在读取相册',
  syncing: '正在查重并补传',
  finished: '相册同步结果',
  cancelled: '同步已停止',
  failed: '相册同步失败',
}

const percent = computed(() => props.progress.total
  ? Math.round(props.progress.processed / props.progress.total * 100)
  : 0)
</script>

<template>
  <section class="w-full max-w-xs space-y-3 rounded-lg border p-4 text-sm">
    <div>
      <h2 class="text-base font-semibold">{{ titles[progress.phase] }}</h2>
      <p class="break-all text-xs text-muted-foreground">{{ progress.account }}</p>
    </div>

    <p v-if="progress.phase === 'scanning'" class="text-muted-foreground">
      正在等待照片权限或读取相册项目。
    </p>
    <p v-if="progress.limited" class="text-xs text-muted-foreground">
      当前为有限相册权限，本次仅处理已授权的项目。
    </p>

    <template v-if="progress.total > 0">
      <div class="space-y-1">
        <Progress v-if="progress.phase === 'syncing'" :model-value="percent" />
        <p class="tabular-nums text-muted-foreground">已处理 {{ progress.processed }} / {{ progress.total }} 项</p>
      </div>
      <ul class="grid grid-cols-2 gap-x-2 gap-y-1 tabular-nums">
        <li>补传：{{ progress.uploaded }}</li>
        <li>云端已存在：{{ progress.existing }}</li>
        <li>索引跳过：{{ progress.remembered }}</li>
        <li>失败待重试：{{ progress.pending }}</li>
        <li v-if="progress.partialLive">实况不完整：{{ progress.partialLive }}</li>
        <li v-if="progress.unavailable">无法同步：{{ progress.unavailable }}</li>
      </ul>
    </template>
    <p v-else-if="progress.phase === 'finished'" class="text-muted-foreground">相册中没有可同步的项目。</p>

    <p v-if="progress.partialLive" class="text-xs text-muted-foreground">
      这些实况照片只有一个组成文件在云端匹配，未重新上传整对。
    </p>
    <p v-if="progress.problem" class="break-all text-xs text-destructive">{{ progress.problem }}</p>
  </section>
</template>
