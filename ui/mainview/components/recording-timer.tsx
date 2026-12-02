import React, { useEffect, useState } from 'react'
import { formatElapsed } from '@/i18n/format'

interface TimerProps {
  // Unix seconds the recording/stream started. Ticks locally every second.
  startUnixSec: number
}

const RecordingTimer: React.FC<TimerProps> = ({ startUnixSec }) => {
  const startMs = startUnixSec * 1000
  const [elapsedSeconds, setElapsedSeconds] = useState<number>(
    Math.max(0, Math.floor((Date.now() - startMs) / 1000))
  )

  useEffect(() => {
    const interval = setInterval(() => {
      setElapsedSeconds(Math.max(0, Math.floor((Date.now() - startMs) / 1000)))
    }, 1000)
    return () => clearInterval(interval)
  }, [startMs])

  return <span>{formatElapsed(elapsedSeconds)}</span>
}

export default RecordingTimer
