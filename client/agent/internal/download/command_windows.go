// Windows 下载器及其合并进程共用独立的作业对象。生命周期见 docs/client-local-download.md。
package download

import (
	"os/exec"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 先挂起再分配作业，避免 yt-dlp 在绑定前启动 FFmpeg。调用方须在 cmd.Wait 后释放作业。
func startTransfer(cmd *exec.Cmd) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	ready := make(chan struct{})
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	cmd.Cancel = sync.OnceValue(func() error {
		// CommandContext 可能在 Start 返回前就收到取消，不能对尚未绑定的空作业执行取消。
		<-ready
		// 终止作业后活动进程数可能先清零，文件句柄却仍未释放。先取得可等待的句柄。
		processes := jobProcesses(job)
		defer waitProcesses(processes)
		if err := windows.TerminateJobObject(job, 1); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	})
	if err = cmd.Start(); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	err = bindTransfer(job, uint32(cmd.Process.Pid))
	close(ready)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		windows.CloseHandle(job)
		return nil, err
	}
	return func() {
		// 工具非正常退出时可能留下没有继承输出管道的进程。
		_ = cmd.Cancel()
		windows.CloseHandle(job)
	}, nil
}

func bindTransfer(job windows.Handle, pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	if err = windows.AssignProcessToJobObject(job, process); err != nil {
		return err
	}
	// os/exec 只保留进程句柄。新建的挂起进程尚未执行程序代码，只有初始线程需要恢复。
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(thread)
		_, err = windows.ResumeThread(thread)
		return err
	}
	return err
}

func jobProcesses(job windows.Handle) []windows.Handle {
	// JOBOBJECT_BASIC_PROCESS_ID_LIST 的前两个 DWORD 是进程总数和实际返回数。
	// 句柄只用于等待。终止操作始终限定在本次作业中，不按快照中的 PID 终止。
	const header = 8 / unsafe.Sizeof(uintptr(0))
	for size := 8; size <= 4096; size *= 2 {
		buf := make([]uintptr, header+uintptr(size))
		err := windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList,
			uintptr(unsafe.Pointer(&buf[0])), uint32(len(buf))*uint32(unsafe.Sizeof(buf[0])), nil)
		if err == windows.ERROR_MORE_DATA {
			continue
		}
		if err != nil {
			return nil
		}
		n := (*[2]uint32)(unsafe.Pointer(&buf[0]))[1]
		var handles []windows.Handle
		for _, pid := range buf[header : header+uintptr(n)] {
			if h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid)); err == nil {
				handles = append(handles, h)
			}
		}
		return handles
	}
	return nil
}

func waitProcesses(handles []windows.Handle) {
	deadline := time.Now().Add(2 * time.Second)
	for _, handle := range handles {
		_, _ = windows.WaitForSingleObject(handle, uint32(max(0, time.Until(deadline).Milliseconds())))
		windows.CloseHandle(handle)
	}
}
