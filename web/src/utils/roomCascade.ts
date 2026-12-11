export interface RoomCascadeValue {
  community: string
  building: string
  unit: string
  floor: string
  roomId: number
}

export function emptyRoomCascade(): RoomCascadeValue {
  return { community: '', building: '', unit: '', floor: '', roomId: 0 }
}

export function roomCascadeFilterCount(value: RoomCascadeValue): number {
  return (value.community ? 1 : 0) + (value.building ? 1 : 0) + (value.unit ? 1 : 0) + (value.floor ? 1 : 0) + (value.roomId ? 1 : 0)
}

export function roomCascadeParams(value: RoomCascadeValue) {
  return {
    community: value.community || undefined,
    building: value.building || undefined,
    unit: value.unit || undefined,
    floor: value.floor || undefined,
    room_id: value.roomId || undefined,
  }
}
