package com.ubermicrostudios.messagesenhanced.util

/**
 * Mention pill colors that stay readable on both dark and light bubble fills.
 * Dark bubbles (the default grey pair, and the chat palettes) get a white pill
 * with near-black text. A light custom bubble gets a dark pill with white text.
 */
object MentionColors {
    const val INK = 0xFF12151C.toInt()
    const val PAPER = 0xFFFFFFFF.toInt()
    const val DARK_PILL = 0xFF1B2430.toInt()

    /** Fill color to text color. */
    fun forBubble(bubble: Int): Pair<Int, Int> {
        return if (luminance(bubble) > 0.62) DARK_PILL to PAPER else PAPER to INK
    }

    fun luminance(color: Int): Double {
        fun channel(component: Int): Double {
            val s = component / 255.0
            return if (s <= 0.04045) s / 12.92 else Math.pow((s + 0.055) / 1.055, 2.4)
        }
        val r = channel((color shr 16) and 0xFF)
        val g = channel((color shr 8) and 0xFF)
        val b = channel(color and 0xFF)
        return 0.2126 * r + 0.7152 * g + 0.0722 * b
    }
}
