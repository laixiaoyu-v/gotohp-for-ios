<script setup lang="ts">
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { TooltipProvider } from '@/components/ui/tooltip'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  SheetTrigger,
} from '@/components/ui/sheet'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { UserPlus } from '@lucide/vue'
import { ConfigManager } from '../bindings/app/core'
import type { PhotoSyncProgress } from '../bindings/app/core/models'
import { Dialogs, Events, System } from '@wailsio/runtime'
import Button from "./components/ui/button/Button.vue"
import GoogleAccountSelect from './components/GoogleAccountSelect.vue'
import GoogleAuthSetup from "./components/GoogleAuthSetup.vue"
import PhotoSyncReport from './components/PhotoSyncReport.vue'
import './index.css'
import SettingsPanel from "./SettingsPanel.vue"
import Upload from './Upload.vue'
import { uploadManager } from './utils/UploadManager'
import Toaster from './components/ui/sonner/Sonner.vue'

import { toast } from "vue-sonner"

const { state: uploadState } = uploadManager
const copyButtonText = ref('复制为 JSON');

// Drag state for dual drop zones
const isDraggingFiles = ref(false)

// Album upload flow state
const showAlbumInput = ref(false)
const pendingFiles = ref<string[]>([])
const pendingFileCount = ref(0)

const selectedOption = ref('')
const options = ref<string[]>([])
const accountNeedsTokenBinding = ref<Record<string, boolean>>({})
const albumNameOrKey = ref('')
const tokenBindingEmail = ref('')
const isExtractingTokenBinding = ref(false)
const isAccountSetupOpen = ref(false)
const removingAccount = ref('')

const isIOS = ref(false)
const photoSyncOpen = ref(false)
const photoSyncAccount = ref('')
const photoSyncProgress = ref<PhotoSyncProgress | null>(null)
const startingPhotoSync = ref(false)
const stoppingPhotoSync = ref(false)
const photoSyncBusy = computed(() => startingPhotoSync.value
  || photoSyncProgress.value?.phase === 'scanning' || photoSyncProgress.value?.phase === 'syncing')

watch(selectedOption, async (newValue) => {
  if (newValue) {
    try {
      await ConfigManager.SetSelected(newValue)
      await updateTokenBindingPrompt(newValue)
      console.log('Successfully updated selected value:', newValue)
    } catch (error) {
      console.error('Failed to update selected value:', error)
      toast.error('更新所选账号失败。')
    }
  } else {
    tokenBindingEmail.value = ''
  }
})

async function updateTokenBindingPrompt(email: string) {
  tokenBindingEmail.value = accountNeedsTokenBinding.value[email] ? email : ''
}

async function refreshCredentials() {
  try {
    const state = await ConfigManager.GetAccounts()
    const nextNeedsTokenBinding: Record<string, boolean> = {}
    const nextOptions = state.accounts.map(account => {
      nextNeedsTokenBinding[account.email] = account.needsTokenBinding
      return account.email
    })

    accountNeedsTokenBinding.value = nextNeedsTokenBinding
    options.value = nextOptions
    selectedOption.value = state.selected || ''
    if (state.selected) {
      await updateTokenBindingPrompt(state.selected)
    } else {
      tokenBindingEmail.value = ''
    }
  } catch (error) {
    console.error('Failed to refresh Google accounts:', error)
    toast.error('获取 Google 账号列表失败', {
      description: error instanceof Error ? error.message : String(error),
    })
  }
}

async function addTokenBindingAliasFromADB() {
  if (!tokenBindingEmail.value) return

  isExtractingTokenBinding.value = true
  try {
    await ConfigManager.AddTokenBindingAliasFromADB(tokenBindingEmail.value)
    await refreshCredentials()
    tokenBindingEmail.value = ''
    toast.success('Token Binding 密钥已添加。')
  } catch (error) {
    console.error('Failed to add token binding key:', error)
    toast.error('添加 Token Binding 密钥失败', {
      description: error instanceof Error ? error.message : String(error),
    })
  } finally {
    isExtractingTokenBinding.value = false
  }
}

async function removeCredentials(email: string) {
  removingAccount.value = email
  try {
    await ConfigManager.RemoveCredentials(email)

    const removedSelectedAccount = selectedOption.value === email
    await refreshCredentials()
    if (removedSelectedAccount && options.value.length > 0 && !selectedOption.value) {
      selectedOption.value = options.value[0]
    }
    toast.success('凭证已删除。')
    return true
  } catch (error) {
    console.error('Failed to remove credentials:', error)
    toast.error('删除凭证失败。')
    return false
  } finally {
    removingAccount.value = ''
  }
}

function openAccountSetup() {
  isAccountSetupOpen.value = true
}

async function importConfigFile() {
  try {
    const files = await Dialogs.OpenFile({
      Title: '选择电脑端的 gotohp.config',
      AllowsMultipleSelection: false,
      CanChooseFiles: true,
      CanChooseDirectories: false,
      Filters: [
        { DisplayName: 'gotohp 配置文件', Pattern: '*.config' },
        { DisplayName: '所有文件', Pattern: '*.*' },
      ],
    })
    const path = Array.isArray(files) ? files[0] : files
    if (!path) return

    const count = await ConfigManager.ImportConfigFile(path)
    await refreshCredentials()
    toast.success(`已导入 ${count} 个账号及全部设置`)
    if (selectedOption.value && accountNeedsTokenBinding.value[selectedOption.value]) {
      toast.warning('该账号需要 Token Binding 密钥，iPhone 上无法从 ADB 读取，请改用 Embedded Setup 凭证。', { duration: 8000 })
    }
  } catch (error) {
    console.error('Failed to import config:', error)
    toast.error('导入配置失败', {
      description: error instanceof Error ? error.message : String(error),
    })
  }
}

async function startUploadWithFiles(files: string | string[]) {
  const list = Array.isArray(files) ? files : files ? [files] : []
  if (list.length === 0) return

  try {
    await ConfigManager.SetAlbumName('')
    await ConfigManager.SetAlbumAutoMode(false)
    await Events.Emit('startUpload', { files: list })
  } catch (error) {
    console.error('Failed to start upload:', error)
    toast.error('开始上传失败', {
      description: error instanceof Error ? error.message : String(error),
    })
  }
}

// Primary button: open the native iOS Photos picker (PHPicker).
function pickPhotosFromLibrary() {
  Events.Emit('openPhotoPicker')
}

function rememberSyncAccount() {
  photoSyncAccount.value = selectedOption.value
}

async function startPhotoSync(full: boolean) {
  if (!photoSyncAccount.value || photoSyncBusy.value || uploadState.isUploading) return

  startingPhotoSync.value = true
  photoSyncProgress.value = null
  photoSyncOpen.value = false
  try {
    await Events.Emit('startPhotoSync', { account: photoSyncAccount.value, full })
  } catch (error) {
    startingPhotoSync.value = false
    toast.error('无法开始相册同步', { description: String(error) })
  }
}

async function cancelPhotoSync() {
  stoppingPhotoSync.value = true
  try {
    await Events.Emit('uploadCancel')
  } catch (error) {
    stoppingPhotoSync.value = false
    toast.error('无法停止相册同步', { description: String(error) })
  }
}

// Fallback: open the Files app picker (kept for videos not in the Photos library).
async function pickFilesFromFilesApp() {
  try {
    const files = await Dialogs.OpenFile({
      Title: '从文件 App 选择照片和视频',
      AllowsMultipleSelection: true,
      CanChooseFiles: true,
      CanChooseDirectories: false,
      Filters: [
        { DisplayName: '照片和视频', Pattern: '*.*' },
      ],
    })
    await startUploadWithFiles(files)
  } catch (error) {
    console.error('Failed to pick files:', error)
    toast.error('无法打开文件选择器', {
      description: error instanceof Error ? error.message : String(error),
    })
  }
}

onMounted(() => {
  void refreshCredentials()
  System.Environment().then(({ OS }) => {
    isIOS.value = OS === 'ios'
  }).catch(error => console.error('Failed to detect runtime platform:', error))
})

const handleCopyClick = () => {
  uploadManager.copyResultsAsJson();
  copyButtonText.value = '已复制';
  setTimeout(() => copyButtonText.value = '复制为 JSON', 1000);
};



// Global drag event handlers to detect file dragging
let dragLeaveTimeout: ReturnType<typeof setTimeout> | null = null

const onDragEnter = (e: DragEvent) => {
  if (!e.dataTransfer?.types.includes('Files')) return
  
  // Clear any pending drag leave timeout
  if (dragLeaveTimeout) {
    clearTimeout(dragLeaveTimeout)
    dragLeaveTimeout = null
  }
  
  isDraggingFiles.value = true
}

const onDragOver = (e: DragEvent) => {
  if (!e.dataTransfer?.types.includes('Files')) return
  e.preventDefault()
  
  // Clear any pending drag leave timeout - we're still dragging
  if (dragLeaveTimeout) {
    clearTimeout(dragLeaveTimeout)
    dragLeaveTimeout = null
  }
}

const onDragLeave = (e: DragEvent) => {
  if (!e.dataTransfer?.types.includes('Files')) return
  
  // Use timeout to detect if we've truly left the window
  // dragover will cancel this if we're still in the window
  if (dragLeaveTimeout) {
    clearTimeout(dragLeaveTimeout)
  }
  dragLeaveTimeout = setTimeout(() => {
    isDraggingFiles.value = false
    dragLeaveTimeout = null
  }, 50)
}

const onDrop = () => {
  // Clear any pending timeout
  if (dragLeaveTimeout) {
    clearTimeout(dragLeaveTimeout)
    dragLeaveTimeout = null
  }
  
  // Delay resetting isDraggingFiles to allow Wails to process the drop target
  // before Vue re-renders and hides the drop zones
  setTimeout(() => {
    isDraggingFiles.value = false
  }, 100)
}

// Album upload confirmation
const confirmAlbumUpload = async () => {
  // Set album name in backend (not persisted to disk)
  await ConfigManager.SetAlbumName(albumNameOrKey.value)
  await ConfigManager.SetAlbumAutoMode(false)
  // Start upload with pending files
  Events.Emit('startUpload', { files: pendingFiles.value })
  showAlbumInput.value = false
  pendingFiles.value = []
  pendingFileCount.value = 0
  albumNameOrKey.value = '' // Reset for next upload
}

const cancelAlbumUpload = () => {
  showAlbumInput.value = false
  pendingFiles.value = []
  pendingFileCount.value = 0
  albumNameOrKey.value = '' // Reset on cancel too
}

// Handle album error event
const albumErrorHandler = (e: Event) => {
  const event = e as CustomEvent<{ AlbumName: string; Error: string }>
  const { AlbumName, Error } = event.detail
  // Check if it's a 404 error (album key not found)
  if (Error.includes('404')) {
    toast.error('相册不存在', {
      description: `相册标识 "${AlbumName}" 不存在或无效。`,
    })
  } else {
    toast.error('创建相册失败', {
      description: `相册 "${AlbumName}"：${Error}`,
    })
  }
}

const uploadErrorHandler = (e: Event) => {
  const event = e as CustomEvent<{ FileName: string; Message: string }>
  const { FileName, Message } = event.detail
  const errorMessage = Message.replace(/^Error:\s*/, '')
  toast.error(FileName ? `上传失败：${FileName}` : '上传失败', {
    description: errorMessage,
    duration: 10000,
    important: true,
  })
}

const photoSyncListeners: (() => void)[] = []

onMounted(() => {
  document.addEventListener('dragenter', onDragEnter)
  document.addEventListener('dragleave', onDragLeave)
  document.addEventListener('dragover', onDragOver)
  document.addEventListener('drop', onDrop)
  window.addEventListener('albumError', albumErrorHandler)
  window.addEventListener('uploadError', uploadErrorHandler)

  // Listen for files-dropped event from backend
  Events.On('files-dropped', async (event: { data: { files: string[]; dropZone: string } }) => {
    if (photoSyncBusy.value) return
    const { files, dropZone } = event.data

    if (dropZone === 'album') {
      // Show album input screen
      pendingFiles.value = files
      pendingFileCount.value = files.length
      showAlbumInput.value = true
    } else {
      try {
        await ConfigManager.SetAlbumName('')
        await ConfigManager.SetAlbumAutoMode(dropZone === 'auto-album')
        await Events.Emit('startUpload', { files })
      } catch (error) {
        console.error('Failed to start upload:', error)
        toast.error('开始上传失败', {
          description: error instanceof Error ? error.message : String(error),
        })
      }
    }
  })

  Events.On('photo-picker-error', (event: { data: string }) => {
    toast.error('无法读取相册原件', {
      description: event.data,
      duration: 10000,
    })
  })

  photoSyncListeners.push(
    Events.On('photo-sync-progress', (event: { data: PhotoSyncProgress }) => {
      photoSyncProgress.value = event.data
      startingPhotoSync.value = false
      if (!photoSyncBusy.value) stoppingPhotoSync.value = false
    }),
    Events.On('photo-sync-start-error', (event: { data: string }) => {
      startingPhotoSync.value = false
      toast.error('无法开始相册同步', { description: event.data })
    }),
    Events.On('uploadStart', () => { photoSyncProgress.value = null }),
  )
})

onUnmounted(() => {
  for (const stop of photoSyncListeners) stop()
  document.removeEventListener('dragenter', onDragEnter)
  document.removeEventListener('dragleave', onDragLeave)
  document.removeEventListener('dragover', onDragOver)
  document.removeEventListener('drop', onDrop)
  window.removeEventListener('albumError', albumErrorHandler)
  window.removeEventListener('uploadError', uploadErrorHandler)
  if (dragLeaveTimeout) {
    clearTimeout(dragLeaveTimeout)
  }
})
</script>

<template>
  <main
    class="flex min-h-screen w-full flex-col items-center"
    style="--wails-draggable: none"
  >
    <!-- Drop zones shown when dragging files -->
    <div
      v-if="!uploadState.isUploading && !photoSyncBusy && isDraggingFiles && options.length > 0"
      class="h-screen w-full flex flex-col gap-3 p-6"
      style="--wails-draggable: none"
    >
      <div
        data-file-drop-target
        data-drop-zone="regular"
        class="flex-1 flex flex-col items-center justify-center border-2 border-dashed border-muted-foreground/50 rounded-xl transition-all duration-200 drop-zone"
      >
        <h2 class="text-xl font-semibold select-none text-muted-foreground">
          仅上传
        </h2>
        <p class="text-sm text-muted-foreground/70 mt-2 select-none text-center px-4">
          上传文件，不加入任何相册
        </p>
      </div>
      <div
        data-file-drop-target
        data-drop-zone="album"
        class="flex-1 flex flex-col items-center justify-center border-2 border-dashed border-muted-foreground/50 rounded-xl transition-all duration-200 drop-zone"
      >
        <h2 class="text-xl font-semibold select-none text-muted-foreground">
          上传到相册
        </h2>
        <p class="text-sm text-muted-foreground/70 mt-2 select-none text-center px-4">
          上传并加入指定相册（需输入相册名称）
        </p>
      </div>
      <div
        data-file-drop-target
        data-drop-zone="auto-album"
        class="flex-1 flex flex-col items-center justify-center border-2 border-dashed border-muted-foreground/50 rounded-xl transition-all duration-200 drop-zone"
      >
        <h2 class="text-xl font-semibold select-none text-muted-foreground">
          自动相册
        </h2>
        <p class="text-sm text-muted-foreground/70 mt-2 select-none text-center px-4">
          按文件夹名称自动创建相册并上传
        </p>
      </div>
    </div>

    <div
      v-else-if="photoSyncBusy"
      class="flex min-h-screen w-full max-w-md flex-col items-center justify-center gap-4 p-6"
    >
      <PhotoSyncReport v-if="photoSyncProgress" :progress="photoSyncProgress" />
      <p v-else class="text-sm text-muted-foreground">正在启动相册同步…</p>
      <Button
        variant="destructive"
        :disabled="startingPhotoSync || stoppingPhotoSync"
        @click="cancelPhotoSync"
      >
        {{ stoppingPhotoSync ? '正在停止…' : '停止同步' }}
      </Button>
    </div>

    <!-- Normal UI (not dragging) -->
    <div
      v-else-if="!uploadState.isUploading"
      class="flex min-h-screen w-full max-w-md flex-col items-center justify-center gap-4 p-6"
      data-file-drop-target
    >
      <template v-if="options.length === 0">
        <div class="flex max-w-xs flex-col items-center gap-4 text-center">
          <div class="flex size-11 items-center justify-center rounded-full bg-muted text-muted-foreground">
            <UserPlus class="size-5" />
          </div>
          <div class="flex flex-col gap-1">
            <h1 class="text-xl font-semibold select-none">
              连接 Google Photos
            </h1>
            <p class="text-sm text-muted-foreground select-none">
              请先添加账号，再上传照片和视频。
            </p>
          </div>
          <Button
            class="cursor-pointer select-none"
            @click="openAccountSetup"
          >
            添加 Google 账号
          </Button>
          <Button
            variant="outline"
            class="cursor-pointer select-none"
            @click="importConfigFile"
          >
            导入电脑端 gotohp.config
          </Button>
        </div>
      </template>

      <template v-else>
        <!-- Show album input screen when files dropped on album zone -->
        <template v-if="showAlbumInput">
          <div
            class="flex flex-col items-center justify-center gap-6 p-8"
            style="--wails-draggable: none"
          >
            <h1 class="text-xl font-semibold select-none">
              上传到相册
            </h1>
            <p class="text-muted-foreground select-none">
              已选择 {{ pendingFileCount }} 个文件，准备上传
            </p>
            
            <div class="flex flex-col gap-2 w-full max-w-xs">
              <Label
                for="album-input"
                class="text-muted-foreground text-sm"
              >相册名称或标识</Label>
              <Input
                id="album-input"
                v-model="albumNameOrKey"
                placeholder="相册名称或 AF1Qip... 标识"
                autofocus
              />
            </div>

            <div class="flex gap-4">
              <Button
                variant="outline"
                class="cursor-pointer select-none"
                @click="cancelAlbumUpload"
              >
                取消
              </Button>
              <Button
                class="cursor-pointer select-none"
                :disabled="!albumNameOrKey.trim()"
                @click="confirmAlbumUpload"
              >
                上传
              </Button>
            </div>
          </div>
        </template>

        <!-- Normal UI when not dragging -->
        <template v-else>
          <h1 class="text-center text-xl font-semibold select-none">
            上传到 Google Photos
          </h1>
          <Sheet v-if="isIOS" v-model:open="photoSyncOpen">
            <SheetTrigger as-child>
              <Button
                class="cursor-pointer select-none"
                :disabled="!selectedOption"
                @click="rememberSyncAccount"
              >
                同步未上传
              </Button>
            </SheetTrigger>
            <SheetContent side="bottom">
              <SheetHeader>
                <SheetTitle>同步相册到 Google Photos</SheetTitle>
                <SheetDescription class="break-all">目标账号：{{ photoSyncAccount }}</SheetDescription>
              </SheetHeader>
              <div class="flex flex-col gap-3 px-4 pb-6">
                <p class="text-sm text-muted-foreground">
                  检查 iOS 已授权的相册项目，只补传云端缺少的原件。首次同步和完整复查可能较久。
                </p>
                <Button @click="startPhotoSync(false)">开始增量同步</Button>
                <Button variant="outline" @click="startPhotoSync(true)">完整复查并补传</Button>
                <SheetClose as-child>
                  <Button variant="ghost">取消</Button>
                </SheetClose>
              </div>
            </SheetContent>
          </Sheet>
          <Button
            :variant="isIOS ? 'outline' : 'default'"
            class="cursor-pointer select-none"
            @click="pickPhotosFromLibrary"
          >
            从相册选择照片 / 视频
          </Button>
          <Button
            variant="outline"
            class="cursor-pointer select-none"
            @click="pickFilesFromFilesApp"
          >
            从文件选择
          </Button>
          <p class="text-sm text-muted-foreground select-none text-center px-4">
            优先从系统相册多选；不在相册里的文件可用“文件”App 入口。
          </p>
          <GoogleAccountSelect
            v-model="selectedOption"
            :options="options"
            :removing-account="removingAccount"
            @item-removed="removeCredentials"
            @add="openAccountSetup"
          />
          <Button
            variant="outline"
            class="cursor-pointer select-none"
            @click="importConfigFile"
          >
            导入电脑端配置
          </Button>
          <div
            v-if="tokenBindingEmail"
            class="w-full max-w-xs border rounded-lg p-3 flex flex-col gap-3"
            style="--wails-draggable: none"
          >
            <p class="text-sm text-muted-foreground">
              此凭证需要从当初抓取它的那台已 Root 的 Android 设备上读取 Token Binding 密钥。
            </p>
            <Button
              class="cursor-pointer select-none"
              :disabled="isExtractingTokenBinding"
              @click="addTokenBindingAliasFromADB"
            >
              {{ isExtractingTokenBinding ? '正在读取 ADB...' : '从 ADB 读取' }}
            </Button>
          </div>

          <Sheet>
            <SheetTrigger>
              <Button
                variant="outline"
                class="cursor-pointer select-none"
              >
                设置
              </Button>
            </SheetTrigger>
            <SheetContent side="bottom">
              <TooltipProvider disable-hoverable-content>
                <SettingsPanel />
              </TooltipProvider>
            </SheetContent>
          </Sheet>

          <PhotoSyncReport v-if="photoSyncProgress" :progress="photoSyncProgress" />
          <div
            v-else-if="uploadState.uploadedFiles > 0 || uploadState.results.fail.length > 0"
            class="flex flex-col items-center gap-2 border rounded-lg p-5 mt-5"
          >
            <h2 class="text-l font-semibold select-none ">
              上传结果
            </h2>
            <Label class="text-muted-foreground">成功：{{ uploadState.results.success.length }}</Label>
            <Label class="text-muted-foreground">失败：{{ uploadState.results.fail.length }}</Label>
            <Label class="text-muted-foreground">跳过：{{ uploadState.results.skipped.length }}</Label>
            <Label class="text-muted-foreground">警告：{{ uploadState.results.warnings.length }}</Label>
            <Button
              variant="outline"
              class="cursor-pointer select-none min-w-[125px]"
              @click="handleCopyClick"
            >
              {{ copyButtonText }}
            </Button>
          </div>
        </template>
      </template>
    </div>
    <div
      v-if="uploadState.isUploading"
      class="h-screen w-full"
    >
      <Upload />
    </div>
    <GoogleAuthSetup
      v-model:open="isAccountSetupOpen"
      @account-added="refreshCredentials"
    />
    <Toaster
      position="bottom-center"
      rich-colors
      expand
      :visible-toasts="4"
    />
  </main>
</template>
