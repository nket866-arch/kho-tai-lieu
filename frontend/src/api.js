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

async function requestJSON(url, options = {}) {
  const response = await fetch(url, {
    ...options,
    headers: {
      Accept: 'application/json',
      'X-Workspace-ID': getWorkspaceId(),
      ...(options.headers || {})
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
    const err = new Error(message)
    err.code = code
    err.status = response.status
    throw err
  }

  return response.json()
}

export function fetchHealth() {
  return requestJSON('/api/health')
}

export function fetchFolders() {
  return requestJSON('/api/folders')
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

export function fetchDocuments(folderId = null) {
  const query = folderId ? `?folder_id=${encodeURIComponent(folderId)}` : ''
  return requestJSON(`/api/documents${query}`)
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
