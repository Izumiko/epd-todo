//go:build windows

package main

import (
	_ "embed"
	"log"
	"sync/atomic"
	"time"

	"fyne.io/systray"
)

//go:embed icon.ico
var trayIcon []byte

func runPlatformLoop(deps appDeps) error {
	var loopErr error

	onReady := func() {
		systray.SetIcon(trayIcon)
		systray.SetTitle("epd-todo")
		systray.SetTooltip("epd-todo")
		systray.SetOnTapped(func() {
			go func() {
				if err := openTarget(deps.webURL); err != nil {
					log.Printf("打开管理界面失败: %v", err)
				}
			}()
		})

		autoStartOn, err := isAutoStartEnabled()
		if err != nil {
			log.Printf("WARN 读取开机自启动状态失败: %v", err)
		}

		mStatus := systray.AddMenuItem("状态: 启动中...", "当前同步与设备状态")
		mStatus.Disable()
		systray.AddSeparator()
		mOpenWeb := systray.AddMenuItem("打开管理界面", "打开 "+deps.webURL)
		mSyncNow := systray.AddMenuItem("立即同步并推送", "立即拉取 Vikunja 待办并推送到墨水屏")
		mAutoSync := systray.AddMenuItemCheckbox("自动同步", "开启或关闭定时同步与零点刷新", deps.store.GetConfig().AutoSync)
		mAutoStart := systray.AddMenuItemCheckbox("开机自启动", "登录 Windows 时自动启动 epd-todo", autoStartOn)
		mOpenLog := systray.AddMenuItem("查看运行日志", "打开运行日志文件")
		if deps.logPath == "" {
			mOpenLog.Disable()
		}
		systray.AddSeparator()
		mQuit := systray.AddMenuItem("退出", "停止服务并退出")

		var syncing atomic.Bool
		refreshCh := make(chan struct{}, 1)
		var lastMenuText, lastTooltip string

		refreshUI := func() {
			st := deps.store.GetState()
			cfg := deps.store.GetConfig()
			menuText, tooltip := formatTrayStatus(st, syncing.Load(), deps.webURL)
			if menuText != lastMenuText {
				mStatus.SetTitle(menuText)
				lastMenuText = menuText
			}
			if tooltip != lastTooltip {
				systray.SetTooltip(tooltip)
				lastTooltip = tooltip
			}
			if cfg.AutoSync != mAutoSync.Checked() {
				if cfg.AutoSync {
					mAutoSync.Check()
				} else {
					mAutoSync.Uncheck()
				}
			}
		}

		refreshUI()

		go func() {
			ticker := time.NewTicker(3 * time.Second)
			defer ticker.Stop()

			httpErrCh := deps.httpErrCh
			for {
				select {
				case <-deps.ctx.Done():
					systray.Quit()
					return
				case err, ok := <-httpErrCh:
					if !ok {
						httpErrCh = nil
						continue
					}
					if err != nil {
						loopErr = err
						deps.cancel()
						systray.Quit()
						return
					}
				case <-refreshCh:
					refreshUI()
				case <-ticker.C:
					refreshUI()
				case <-mOpenWeb.ClickedCh:
					if err := openTarget(deps.webURL); err != nil {
						deps.sched.AddLog("WARN", "打开管理界面失败: "+err.Error())
					}
				case <-mSyncNow.ClickedCh:
					if syncing.CompareAndSwap(false, true) {
						mSyncNow.Disable()
						mSyncNow.SetTitle("正在同步并推送...")
						refreshUI()
						go func() {
							defer func() {
								syncing.Store(false)
								mSyncNow.SetTitle("立即同步并推送")
								mSyncNow.Enable()
								select {
								case refreshCh <- struct{}{}:
								default:
								}
							}()
							_ = deps.sched.SyncAndPush(deps.ctx, true)
						}()
					}
				case <-mAutoSync.ClickedCh:
					cfg := deps.store.GetConfig()
					cfg.AutoSync = !cfg.AutoSync
					if err := deps.store.SaveConfig(cfg); err != nil {
						deps.sched.AddLog("WARN", "切换自动同步失败: "+err.Error())
						continue
					}
					deps.sched.InvalidateTaskCache()
					if cfg.AutoSync {
						mAutoSync.Check()
						deps.sched.AddLog("INFO", "已开启自动同步")
					} else {
						mAutoSync.Uncheck()
						deps.sched.AddLog("INFO", "已暂停自动同步")
					}
				case <-mAutoStart.ClickedCh:
					next := !mAutoStart.Checked()
					if err := setAutoStart(next); err != nil {
						deps.sched.AddLog("WARN", "设置开机自启动失败: "+err.Error())
						continue
					}
					if next {
						mAutoStart.Check()
						deps.sched.AddLog("INFO", "已开启开机自启动")
					} else {
						mAutoStart.Uncheck()
						deps.sched.AddLog("INFO", "已关闭开机自启动")
					}
				case <-mOpenLog.ClickedCh:
					if deps.logPath != "" {
						if err := openTarget(deps.logPath); err != nil {
							deps.sched.AddLog("WARN", "打开运行日志失败: "+err.Error())
						}
					}
				case <-mQuit.ClickedCh:
					deps.cancel()
					systray.Quit()
					return
				}
			}
		}()
	}

	onExit := func() {
		deps.cancel()
	}

	systray.Run(onReady, onExit)
	return loopErr
}
