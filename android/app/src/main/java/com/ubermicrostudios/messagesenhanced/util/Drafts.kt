package com.ubermicrostudios.messagesenhanced.util

/** Pure rules for per-conversation composer drafts (local only, never synced). */
object Drafts {
    const val MAX_CHARS = 20_000

    /** What to store for typed text: blank (erased) means delete the draft. */
    fun normalize(text: String?): String? {
        val t = text.orEmpty()
        if (t.isBlank()) return null
        return if (t.length > MAX_CHARS) t.take(MAX_CHARS) else t
    }

    /**
     * Shared content into a chat that already has a draft: shared wins when there
     * is no draft; otherwise keep the draft and append the shared text on a new
     * line (skipping it if the draft already contains it).
     */
    fun mergeShared(saved: String?, shared: String?): String {
        val s = saved.orEmpty()
        val n = shared.orEmpty()
        if (n.isBlank()) return s
        if (s.isBlank()) return n
        if (s.contains(n.trim())) return s
        return s.trimEnd() + "\n" + n
    }

    /** Chat list preview text for a conversation with a draft. */
    fun listPreview(draft: String): String =
        "Draft: " + draft.replace('\n', ' ').replace('\u00A0', ' ').trim()

    /**
     * Composer text left after [sentSnapshot] is handed to a send.
     * An exact match clears. Characters typed onto the end of that snapshot stay.
     * A box that no longer starts with the snapshot is left as the user has it.
     */
    fun afterSend(current: String, sentSnapshot: String): String {
        if (sentSnapshot.isEmpty()) return current
        if (current == sentSnapshot) return ""
        if (current.startsWith(sentSnapshot)) return current.substring(sentSnapshot.length)
        return current
    }

    /**
     * One edit that arrives while [pendingCut] is still the unsent snapshot.
     * The cut is applied once: a later message that happens to start the same way is kept.
     */
    fun typedWhileSending(typed: String, pendingCut: String?): String =
        if (pendingCut.isNullOrEmpty()) typed else afterSend(typed, pendingCut)
}
