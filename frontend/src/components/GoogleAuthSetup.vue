<script setup lang="ts">
import { ref, watch } from 'vue'
import { Clipboard } from '@wailsio/runtime'
import { toast } from 'vue-sonner'
import { ChevronDown, Copy } from '@lucide/vue'
import { ConfigManager } from '../../bindings/app/core'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Sheet,
  SheetContent,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'

const embeddedSetupURL = 'https://accounts.google.com/EmbeddedSetup'

const emit = defineEmits<{
  (event: 'account-added'): void
}>()

const isOpen = defineModel<boolean>('open', { default: false })
const oauthToken = ref('')
const rawCredential = ref('')
const isConnecting = ref(false)
const isAddingRawCredential = ref(false)
const showAdvanced = ref(false)

watch(isOpen, (open) => {
  if (!open) {
    oauthToken.value = ''
    rawCredential.value = ''
    showAdvanced.value = false
  }
})

async function copySignInURL() {
  try {
    await Clipboard.SetText(embeddedSetupURL)
    toast.success('登录地址已复制', { description: embeddedSetupURL })
  } catch (error) {
    toast.error('复制登录地址失败', {
      description: error instanceof Error ? error.message : String(error),
    })
  }
}

async function pasteFromClipboard() {
  try {
    const text = (await Clipboard.Text()).trim()
    if (!text) {
      toast.error('剪贴板为空')
      return
    }
    oauthToken.value = text
    toast.success('已粘贴剪贴板内容')
  } catch (error) {
    toast.error('读取剪贴板失败', {
      description: error instanceof Error ? error.message : String(error),
    })
  }
}

async function connectAccount() {
  const normalizedToken = oauthToken.value.trim()
  if (!normalizedToken) return

  isConnecting.value = true
  try {
    const connectedEmail = await ConfigManager.AddGoogleAccount(normalizedToken)
    oauthToken.value = ''
    isOpen.value = false
    emit('account-added')
    toast.success('Google 账号已连接。', {
      description: connectedEmail,
    })
  } catch (error) {
    toast.error('连接 Google 账号失败', {
      description: error instanceof Error ? error.message : String(error),
    })
  } finally {
    oauthToken.value = ''
    isConnecting.value = false
  }
}

async function addRawCredential() {
  const credential = rawCredential.value.trim()
  if (!credential) return

  isAddingRawCredential.value = true
  try {
    await ConfigManager.AddCredentials(credential)
    rawCredential.value = ''
    isOpen.value = false
    emit('account-added')
    toast.success('凭证已添加。')
  } catch (error) {
    toast.error('添加凭证失败', {
      description: error instanceof Error ? error.message : String(error),
    })
  } finally {
    isAddingRawCredential.value = false
  }
}
</script>

<template>
  <Sheet v-model:open="isOpen">
    <SheetContent
      side="bottom"
      class="max-h-[92vh] overflow-y-auto"
      style="--wails-draggable: none"
    >
      <div class="mx-auto flex w-full max-w-sm flex-col px-5 pt-1 pb-6">
        <SheetHeader class="gap-0 px-0 pb-4 text-center">
          <SheetTitle>连接 Google Photos</SheetTitle>
        </SheetHeader>

        <div class="flex flex-col gap-4">
          <!-- Step 1: copy sign-in URL for desktop -->
          <div class="flex flex-col gap-2">
            <p class="flex items-center gap-2 text-sm font-medium select-none">
              <span class="flex size-5 shrink-0 items-center justify-center rounded-full bg-muted text-xs">1</span>
              复制登录地址，发到电脑上打开
            </p>
            <Button
              type="button"
              variant="outline"
              class="cursor-pointer select-none"
              :disabled="isConnecting"
              @click="copySignInURL"
            >
              <Copy class="size-4" />
              复制登录地址
            </Button>
            <div class="rounded-lg border bg-muted/30 p-3 text-xs leading-snug text-muted-foreground">
              <p class="mb-1.5 font-medium text-foreground">去电脑操作：</p>
              <ol class="list-decimal space-y-1 pl-5">
                <li>把上面复制的链接粘贴到电脑浏览器并打开。</li>
                <li>
                  登录你要添加的 Google 账号，点 <span class="text-foreground">I agree（我同意）</span>；页面一直转圈是正常的。
                </li>
                <li>按 F12 → Application/Storage → Cookies → accounts.google.com。</li>
                <li>复制 <code class="text-foreground">oauth_token</code> 的值，传回 iPhone。</li>
                <li>在下面点“从剪贴板粘贴”或长按输入框粘贴，然后点“连接账号”。</li>
              </ol>
            </div>
          </div>

          <!-- Step 2: paste token -->
          <div class="flex flex-col gap-2">
            <Label
              for="google-oauth-token"
              class="flex items-center gap-2 text-sm font-medium"
            >
              <span class="flex size-5 shrink-0 items-center justify-center rounded-full bg-muted text-xs">2</span>
              粘贴 oauth_token 值
            </Label>
            <Input
              id="google-oauth-token"
              v-model="oauthToken"
              type="password"
              autocomplete="off"
              spellcheck="false"
              placeholder="粘贴 oauth_token 值"
              :disabled="isConnecting"
              @keydown.enter="connectAccount"
            />
            <Button
              type="button"
              variant="outline"
              class="cursor-pointer select-none"
              :disabled="isConnecting"
              @click="pasteFromClipboard"
            >
              从剪贴板粘贴
            </Button>
            <Button
              type="button"
              class="cursor-pointer select-none"
              :disabled="!oauthToken.trim() || isConnecting"
              @click="connectAccount"
            >
              {{ isConnecting ? '正在连接...' : '连接账号' }}
            </Button>
          </div>
        </div>

        <div class="mt-4 border-t pt-3">
          <button
            type="button"
            class="flex w-full items-center gap-1 text-xs text-muted-foreground select-none hover:text-foreground"
            @click="showAdvanced = !showAdvanced"
          >
            <ChevronDown
              class="size-3.5 transition-transform"
              :class="showAdvanced && 'rotate-180'"
            />
            改为粘贴已抓取的完整凭证
          </button>
          <div
            v-if="showAdvanced"
            class="mt-3 flex flex-col gap-2"
          >
            <Input
              id="google-raw-credential"
              v-model="rawCredential"
              type="password"
              autocomplete="off"
              spellcheck="false"
              placeholder="androidId=...&Email=..."
              :disabled="isAddingRawCredential"
              @keydown.enter="addRawCredential"
            />
            <Button
              type="button"
              variant="outline"
              class="cursor-pointer select-none"
              :disabled="!rawCredential.trim() || isAddingRawCredential"
              @click="addRawCredential"
            >
              {{ isAddingRawCredential ? '正在添加...' : '添加凭证' }}
            </Button>
          </div>
        </div>
      </div>
    </SheetContent>
  </Sheet>
</template>
