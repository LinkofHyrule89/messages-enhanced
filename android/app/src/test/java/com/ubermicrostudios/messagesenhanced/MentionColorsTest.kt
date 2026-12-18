package com.ubermicrostudios.messagesenhanced

import com.ubermicrostudios.messagesenhanced.util.MentionColors
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class MentionColorsTest {
    @Test fun darkAndGreyBubblesUseAWhitePill() {
        // Default outgoing grey and incoming charcoal, plus the web teal bubble.
        for (bubble in intArrayOf(0xFF505760.toInt(), 0xFF2B2E34.toInt(), 0xFF0B4F71.toInt(), 0xFF1F5FBF.toInt())) {
            val (fill, ink) = MentionColors.forBubble(bubble)
            assertEquals(MentionColors.PAPER, fill)
            assertEquals(MentionColors.INK, ink)
            assertTrue(MentionColors.luminance(ink) < 0.2)
        }
    }

    @Test fun lightBubblesUseADarkPill() {
        for (bubble in intArrayOf(0xFFFFFFFF.toInt(), 0xFFE8EAED.toInt(), 0xFFF4F6F8.toInt())) {
            val (fill, ink) = MentionColors.forBubble(bubble)
            assertEquals(MentionColors.DARK_PILL, fill)
            assertEquals(MentionColors.PAPER, ink)
            assertTrue(MentionColors.luminance(fill) < 0.15)
        }
    }
}
