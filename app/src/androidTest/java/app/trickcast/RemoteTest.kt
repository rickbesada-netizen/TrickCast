package app.trickcast

import android.content.Intent
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.UiDevice
import androidx.test.uiautomator.UiObject2
import androidx.test.uiautomator.Until
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.net.URL
import java.util.regex.Pattern

/** Finds, pairs with and controls the pretend Google TV that tools/test_tv.py runs on the host. */
class RemoteTest {
    private val phone = UiDevice.getInstance(InstrumentationRegistry.getInstrumentation())
    private val context = InstrumentationRegistry.getInstrumentation().targetContext

    private fun told() = URL("http://10.0.2.2:8999/log").readText()

    private fun picture(name: String) {
        phone.executeShellCommand("mkdir -p /sdcard/shots")
        phone.executeShellCommand("screencap -p /sdcard/shots/$name.png")
    }

    /** By what it says or, for a picture button, what a screen reader says. */
    private fun find(text: String, seconds: Int = 40): UiObject2 {
        val end = System.currentTimeMillis() + seconds * 1000
        while (System.currentTimeMillis() < end) {
            val pattern = Pattern.compile(text)
            (phone.findObject(By.text(pattern)) ?: phone.findObject(By.desc(pattern)))?.let { return it }
            Thread.sleep(300)
        }
        picture("missing-${text.filter { it.isLetter() }}")
        throw AssertionError("\"$text\" did not appear")
    }

    private fun hears(what: String) {
        repeat(40) {
            if (what in told()) return
            Thread.sleep(250)
        }
        throw AssertionError("the TV was not told $what: ${told()}")
    }

    @Test
    fun controlsAGoogleTv() {
        phone.executeShellCommand("pm grant app.trickcast android.permission.RECORD_AUDIO")
        context.startActivity(context.packageManager.getLaunchIntentForPackage("app.trickcast")!!
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK))
        find("TV remote").click()
        find("(?s).*Lounge TV.*", 60) // found by searching the network, not told
        picture("6-tvs")
        find("(?s).*Lounge TV.*").click()
        find("Type the 6 letters.*")
        hears("\"code\"")
        val code = Regex("\"code\", \"(\\w{6})\"").findAll(told()).last().groupValues[1]
        val box = phone.wait(Until.findObject(By.clazz("android.widget.EditText")), 5000)
        assertNotNull("no box for the code", box)
        box.text = code
        find("Connect").click()
        find("Home").click()
        hears("\"HOME\"")
        picture("7-remote")
        phone.pressKeyCode(android.view.KeyEvent.KEYCODE_VOLUME_UP)
        hears("\"VOLUME_UP\"")
        find("Voice").click()
        Thread.sleep(3000)
        picture("8-voice")
        hears("\"voice begin\"")
        if (phone.hasObject(By.text("Listening"))) find("Listening").click()
        hears("\"voice end\"")
        assertTrue(Regex("\"voice end\", [1-9]").containsMatchIn(told()))
    }
}
