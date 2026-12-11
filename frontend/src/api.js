const WORKSPACE_STORAGE_KEY = 'kho_workspace_id'
const WORKSPACE_ID_RE = /^[a-zA-Z0-9_-]{1,64}$/

function generateWorkspaceId() {
  const bytes = new Uint8Array(8)
  crypto.getRandomValues(bytes)
  return 'kho-' + Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('')
}

function isLocalHost() {
  const host = window.location.hostname
  return host === '127.0.0.1' || host === 'localhost'
}

export function getWorkspaceId() {
  const params = new URLSearchParams(window.location.search)
  const fromUrl = (params.get('kho') || '').trim()
  if (WORKSPACE_ID_RE.test(fromUrl)) {
    localStorage.setItem(WORKSPACE_STORAGE_KEY, fromUrl)
    return fromUrl
  }

  const saved = (localStorage.getItem(WORKSPACE_STORAGE_KEY) || '').trim()
  if (WORKSPACE_ID_RE.test(saved)) {
    return saved
  }

  const initial = isLocalHost() ? 'default' : generateWorkspaceId()
  localStorage.setItem(WORKSPACE_STORAGE_KEY, initial)
  return initial
}

export function setWorkspaceId(nextId) {
  const trimmed = (nextId || '').trim()
  if (!WORKSPACE_ID_RE.test(trimmed)) {
    throw new Error('Mã kho chỉ gồm chữ, số, dấu gạch ngang hoặc gạch dưới (1–64 ký tự)')
  }
  localStorage.setItem(WORKSPACE_STORAGE_KEY, trimmed)
  const url = new URL(window.location.href)
  url.searchParams.set('kho', trimmed)
  window.history.replaceState({}, '', url.toString())
  return trimmed
}

export function createNewWorkspaceId() {
  return setWorkspaceId(generateWorkspaceId())
}

const RETRYABLE_HTTP_STATUS = new Set([408, 429, 500, 502, 503, 504])
const DEFAULT_REQUEST_TIMEOUT_MS = 25000

function sleepWithSignal(ms, signal) {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new DOMException('Aborted', 'AbortError'))
      return
    }
    const timer = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    function onAbort() {
      clearTimeout(timer)
      reject(new DOMException('Aborted', 'AbortError'))
    }
    signal?.addEventListener('abort', onAbort, { once: true })
  })
}

async function requestJSON(url, options = {}) {
  const {
    retries,
    timeoutMs = DEFAULT_REQUEST_TIMEOUT_MS,
    onRetry,
    ...fetchOptions
  } = options
  const method = (fetchOptions.method || 'GET').toUpperCase()
  const maxRetries = typeof retries === 'number'
    ? retries
    : (method === 'GET' || method === 'HEAD' ? 2 : 0)

  for (let attempt = 0; attempt <= maxRetries; attempt++) {
    if (fetchOptions.signal?.aborted) {
      throw new DOMException('Aborted', 'AbortError')
    }

    const attemptController = new AbortController()
    const onOuterAbort = () => attemptController.abort(fetchOptions.signal.reason)
    if (fetchOptions.signal) {
      fetchOptions.signal.addEventListener('abort', onOuterAbort, { once: true })
    }
    const timeoutId = timeoutMs > 0
      ? setTimeout(() => attemptController.abort('TIMEOUT'), timeoutMs)
      : null

    try {
      const response = await fetch(url, {
        ...fetchOptions,
        signal: attemptController.signal,
        headers: {
          Accept: 'application/json',
          'X-Workspace-ID': getWorkspaceId(),
          ...(fetchOptions.headers || {})
        }
      })

      if (!response.ok) {
        let message = `Lỗi máy chủ (${response.status})`
        let code = ''
        try {
          const errBody = await response.json()
          if (errBody && errBody.error) {
            message = errBody.error
          }
          if (errBody && errBody.code) {
            code = errBody.code
          }
        } catch {
          // Giữ thông báo mặc định nếu phản hồi không phải JSON.
        }

        if (RETRYABLE_HTTP_STATUS.has(response.status) && attempt < maxRetries) {
          onRetry?.(attempt + 1, message)
          await sleepWithSignal(1000 * (attempt + 1), fetchOptions.signal)
          continue
        }

        const err = new Error(message)
        err.code = code
        err.status = response.status
        throw err
      }

      return await response.json()
    } catch (err) {
      if (fetchOptions.signal?.aborted) {
        throw err
      }
      const isTimeout = attemptController.signal.aborted && attemptController.signal.reason === 'TIMEOUT'
      const normalizedErr = isTimeout
        ? new Error('Hết thời gian chờ phản hồi từ máy chủ')
        : err

      const isTransientNetwork = isTimeout || err instanceof TypeError
      if (isTransientNetwork && attempt < maxRetries) {
        onRetry?.(attempt + 1, normalizedErr.message)
        await sleepWithSignal(1000 * (attempt + 1), fetchOptions.signal)
        continue
      }
      throw normalizedErr
    } finally {
      if (timeoutId !== null) {
        clearTimeout(timeoutId)
      }
      if (fetchOptions.signal) {
        fetchOptions.signal.removeEventListener('abort', onOuterAbort)
      }
    }
  }
}

export function fetchHealth(options = {}) {
  return requestJSON('/api/health', options)
}

export function fetchFolders(options = {}) {
  return requestJSON('/api/folders', options)
}

export function createFolder(name, parentId = null) {
  return requestJSON('/api/folders', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({
      name,
      parent_id: parentId && parentId !== 'root' ? parentId : null
    })
  })
}

export function renameFolder(folderId, name) {
  return requestJSON(`/api/folders/${encodeURIComponent(folderId)}`, {
    method: 'PATCH',
    headers: {
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ name })
  })
}

export function fetchDocuments(folderId = null, options = {}) {
  const query = folderId ? `?folder_id=${encodeURIComponent(folderId)}` : ''
  return requestJSON(`/api/documents${query}`, options)
}

export function searchDocuments(queryText, folderId = null, signal = undefined) {
  const params = new URLSearchParams()
  params.set('q', queryText)
  if (folderId) {
    params.set('folder_id', folderId)
  }
  return requestJSON(`/api/documents/search?${params.toString()}`, { signal })
}

export function fetchDocumentPreview(documentId, { sheet = '', query = '', signal } = {}) {
  const params = new URLSearchParams()
  if (sheet) params.set('sheet', sheet)
  if (query && query.trim()) params.set('q', query.trim())
  const qs = params.toString()
  return requestJSON(`/api/documents/${encodeURIComponent(documentId)}/preview${qs ? `?${qs}` : ''}`, {
    signal
  })
}

export function fetchEditableContent(documentId, { signal } = {}) {
  return requestJSON(`/api/documents/${encodeURIComponent(documentId)}/edit`, { signal })
}

export function saveDocumentContent(documentId, content) {
  return requestJSON(`/api/documents/${encodeURIComponent(documentId)}/content`, {
    method: 'PUT',
    headers: {
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ content })
  })
}

export function uploadDocument(file, folderId = null, onProgress = null) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest()
    xhr.open('POST', '/api/documents')
    xhr.timeout = 120000
    xhr.setRequestHeader('X-Workspace-ID', getWorkspaceId())

    xhr.upload.onprogress = (event) => {
      if (event.lengthComputable && typeof onProgress === 'function') {
        const percent = Math.round((event.loaded / event.total) * 100)
        onProgress(percent)
      }
    }

    xhr.onload = () => {
      let payload = null
      try {
        payload = JSON.parse(xhr.responseText || '{}')
      } catch {
        payload = null
      }

      if (xhr.status >= 200 && xhr.status < 300) {
        resolve(payload)
      } else {
        reject(new Error(payload?.error || `Tải lên thất bại (${xhr.status})`))
      }
    }

    xhr.onerror = () => {
      reject(new Error('Mất kết nối tới máy chủ khi tải file lên'))
    }

    xhr.ontimeout = () => {
      reject(new Error('Quá thời gian chờ khi tải file lên máy chủ'))
    }

    const formData = new FormData()
    if (folderId && folderId !== 'root') {
      formData.append('folder_id', folderId)
    }
    formData.append('file', file)
    xhr.send(formData)
  })
}

export function getDocumentContentUrl(documentId) {
  return `/api/documents/${encodeURIComponent(documentId)}/content?kho=${encodeURIComponent(getWorkspaceId())}`
}

export function getDocumentDownloadUrl(documentId) {
  return `/api/documents/${encodeURIComponent(documentId)}/download?kho=${encodeURIComponent(getWorkspaceId())}`
}

export function deleteDocument(documentId) {
  return requestJSON(`/api/documents/${encodeURIComponent(documentId)}`, {
    method: 'DELETE'
  })
}

export function renameDocument(documentId, displayName) {
  return requestJSON(`/api/documents/${encodeURIComponent(documentId)}`, {
    method: 'PATCH',
    headers: {
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ display_name: displayName })
  })
}

export function deleteDocumentsBulk(ids) {
  return requestJSON('/api/documents/bulk-delete', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json'
    },
    body: JSON.stringify({ ids })
  })
}

export async function convertDocument({ file = null, documentId = '', target, saveToLibrary = false, folderId = null }) {
  const formData = new FormData()
  formData.append('target', target)
  formData.append('save_to_library', saveToLibrary ? 'true' : 'false')
  if (folderId && folderId !== 'root') {
    formData.append('folder_id', folderId)
  }
  if (documentId) {
    formData.append('document_id', documentId)
  } else if (file) {
    formData.append('file', file)
  }

  const response = await fetch('/api/convert', {
    method: 'POST',
    headers: {
      'X-Workspace-ID': getWorkspaceId()
    },
    body: formData
  })

  if (!response.ok) {
    let payload = null
    try {
      payload = await response.json()
    } catch {
      payload = null
    }
    throw new Error(payload?.error || `Chuyển đổi thất bại (${response.status})`)
  }

  if (saveToLibrary) {
    return response.json()
  }

  const blob = await response.blob()
  const rawHeader = response.headers.get('X-Converted-Filename') || ''
  let filename = rawHeader ? decodeURIComponent(rawHeader) : `tai-lieu-chuyen-doi.${target}`
  return { blob, filename }
}
