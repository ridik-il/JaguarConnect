/*
 * Test only. run.sh compiles ipod_audio.c with this file included first, so that the driver
 * source stays as shipped. Parameters make a call of the driver fail or take longer.
 */
#include <linux/kernel.h>
#include <linux/module.h>
#include <linux/delay.h>
#include <linux/usb/composite.h>
#include <linux/usb/gadget.h>
#include <linux/usb/audio.h>
#include <linux/hid.h>
#include <linux/cdev.h>
#include <linux/poll.h>
#include <linux/kfifo.h>
#include <sound/core.h>
#include <sound/pcm.h>
#include <sound/pcm_params.h>
#include <linux/platform_device.h>
#undef pr_fmt	/* ipod_audio.c defines its own */

/* Fail the nth call from now on. 0: none. */
static uint fail_config, fail_enable, fail_alloc, fail_queue;
module_param(fail_config, uint, 0644);
module_param(fail_enable, uint, 0644);
module_param(fail_alloc, uint, 0644);
module_param(fail_queue, uint, 0644);
/* Milliseconds before the audio data is copied, and before a request is queued. */
static uint delay_copy, delay_queue;
module_param(delay_copy, uint, 0644);
module_param(delay_queue, uint, 0644);

static inline bool inject(uint *n, const char *what)
{
	if (!*n || --*n)
		return false;
	printk(KERN_INFO "injected: %s fails\n", what);
	return true;
}

#define config_ep_by_speed(...) \
	(inject(&fail_config, "config_ep_by_speed") ? -EIO : config_ep_by_speed(__VA_ARGS__))
#define usb_ep_enable(...) \
	(inject(&fail_enable, "usb_ep_enable") ? -ENOMEM : usb_ep_enable(__VA_ARGS__))
#define usb_ep_alloc_request(...) \
	(inject(&fail_alloc, "usb_ep_alloc_request") ? NULL : usb_ep_alloc_request(__VA_ARGS__))
#define usb_ep_queue(...) \
	({ mdelay(delay_queue); \
	   inject(&fail_queue, "usb_ep_queue") ? -EAGAIN : usb_ep_queue(__VA_ARGS__); })
#undef memcpy
#define memcpy(...) ({ mdelay(delay_copy); __builtin_memcpy(__VA_ARGS__); })
