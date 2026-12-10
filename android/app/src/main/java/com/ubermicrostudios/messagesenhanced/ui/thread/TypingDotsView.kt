package com.ubermicrostudios.messagesenhanced.ui.thread

import android.animation.ValueAnimator
import android.content.Context
import android.database.ContentObserver
import android.graphics.Canvas
import android.graphics.Paint
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.util.AttributeSet
import android.util.TypedValue
import android.view.View
import android.view.animation.LinearInterpolator
import androidx.core.content.ContextCompat
import com.ubermicrostudios.messagesenhanced.R
import com.ubermicrostudios.messagesenhanced.util.TypingIndicator

/**
 * Three dots on the conversation background. They bounce and fade in a loop.
 * When the animator duration scale is 0 they stay still, at a steady opacity.
 * The fill is the theme `colorOnSurface`, so a dark theme gets light dots and
 * a light theme gets dark ones.
 */
class TypingDotsView @JvmOverloads constructor(
    context: Context,
    attrs: AttributeSet? = null,
    defStyleAttr: Int = 0,
) : View(context, attrs, defStyleAttr) {

    private val paint = Paint(Paint.ANTI_ALIAS_FLAG)
    private val mainHandler = Handler(Looper.getMainLooper())
    private val durationObserver = object : ContentObserver(mainHandler) {
        override fun onChange(selfChange: Boolean) {
            if (!isAttachedToWindow) return
            syncMotion()
        }
    }
    private var animator: ValueAnimator? = null
    private var phase = 0f
    private var dotColor = 0xFFF2F4F7.toInt()
    private var watchingScale = false

    override fun onAttachedToWindow() {
        super.onAttachedToWindow()
        resolveColor()
        if (!watchingScale) {
            watchingScale = runCatching {
                context.contentResolver.registerContentObserver(
                    Settings.Global.getUriFor(Settings.Global.ANIMATOR_DURATION_SCALE),
                    false,
                    durationObserver,
                )
                true
            }.getOrDefault(false)
        }
        syncMotion()
    }

    override fun onDetachedFromWindow() {
        if (watchingScale) {
            runCatching { context.contentResolver.unregisterContentObserver(durationObserver) }
            watchingScale = false
        }
        stopLoop()
        super.onDetachedFromWindow()
    }

    override fun onVisibilityAggregated(isVisible: Boolean) {
        super.onVisibilityAggregated(isVisible)
        if (isVisible) resolveColor()
        syncMotion()
    }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val density = resources.displayMetrics.density
        val width = (
            (TypingIndicator.DOT_DIAMETER_DP * TypingIndicator.DOT_COUNT) +
                (TypingIndicator.DOT_GAP_DP * (TypingIndicator.DOT_COUNT - 1))
            ) * density
        val height = TypingIndicator.AVATAR_SIZE_DP * density
        setMeasuredDimension(
            resolveSize(width.toInt(), widthMeasureSpec),
            resolveSize(height.toInt(), heightMeasureSpec),
        )
    }

    override fun onDraw(canvas: Canvas) {
        val animate = animator?.isRunning == true
        val density = resources.displayMetrics.density
        val diameter = TypingIndicator.DOT_DIAMETER_DP * density
        val gap = TypingIndicator.DOT_GAP_DP * density
        val liftPx = TypingIndicator.DOT_LIFT_DP * density
        val total = diameter * TypingIndicator.DOT_COUNT + gap * (TypingIndicator.DOT_COUNT - 1)
        var cx = (width - total) / 2f + diameter / 2f
        val cy = height / 2f
        val radius = diameter / 2f
        for (index in 0 until TypingIndicator.DOT_COUNT) {
            val local = if (animate) TypingIndicator.localTime(phase, index) else 0f
            paint.color = TypingIndicator.applyAlpha(dotColor, TypingIndicator.alphaAt(local, animate))
            val lift = TypingIndicator.liftAt(local, animate)
            canvas.drawCircle(cx, cy - lift * liftPx, radius, paint)
            cx += diameter + gap
        }
    }

    private fun resolveColor() {
        val tv = TypedValue()
        val resolved = context.theme.resolveAttribute(
            com.google.android.material.R.attr.colorOnSurface,
            tv,
            true,
        )
        dotColor = when {
            !resolved -> ContextCompat.getColor(context, R.color.text)
            tv.resourceId != 0 -> ContextCompat.getColor(context, tv.resourceId)
            else -> tv.data
        }
    }

    private fun syncMotion() {
        if (!isAttachedToWindow) return
        val run = isShown && !isInEditMode && animationsOn()
        if (run) startLoop() else stopLoop()
        invalidate()
    }

    private fun animationsOn(): Boolean {
        val scale = runCatching {
            Settings.Global.getFloat(context.contentResolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f)
        }.getOrDefault(1f)
        return TypingIndicator.animationsEnabled(scale) && ValueAnimator.areAnimatorsEnabled()
    }

    private fun startLoop() {
        if (animator?.isRunning == true) return
        animator = ValueAnimator.ofFloat(0f, 1f).apply {
            duration = TypingIndicator.CYCLE_MS
            repeatCount = ValueAnimator.INFINITE
            interpolator = LinearInterpolator()
            addUpdateListener { anim ->
                if (!ValueAnimator.areAnimatorsEnabled()) {
                    post {
                        stopLoop()
                        invalidate()
                    }
                    return@addUpdateListener
                }
                phase = anim.animatedValue as Float
                invalidate()
            }
            start()
        }
    }

    private fun stopLoop() {
        val running = animator
        animator = null
        phase = 0f
        running?.cancel()
    }
}
