package com.ubermicrostudios.messagesenhanced.push

/**
 * Intent extras for opening a conversation from a notification tap.
 * Cold start, background (singleTask onNewIntent), and a restored task all
 * use the same action and conversation extra.
 */
object NotificationOpen {
    const val ACTION = "com.ubermicrostudios.messagesenhanced.OPEN_THREAD"
    const val EXTRA_CONV = "conv"
    const val EXTRA_CONVERSATION_ID = "conversation_id"

    fun conversationId(action: String?, extras: Map<String, String?>): String {
        if (action != ACTION) return ""
        val conv = extras[EXTRA_CONV]?.trim().orEmpty()
        if (conv.isNotEmpty()) return conv
        return extras[EXTRA_CONVERSATION_ID]?.trim().orEmpty()
    }
}

/**
 * Opening a conversation (from a tap or in-app) always drops that chat's
 * notification first, then marks the conversation read on the server.
 */
object ConversationRead {
    suspend fun apply(
        conversationId: String,
        dismiss: (String) -> Unit,
        markRead: suspend (String) -> Unit,
    ) {
        val id = conversationId.trim()
        if (id.isEmpty()) return
        dismiss(id)
        markRead(id)
    }
}
