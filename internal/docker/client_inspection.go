package docker

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"
)

// ContainerInfo represents container information
type ContainerInfo struct {
	ID              string                   `json:"Id"`
	Name            string                   `json:"Name"`
	Image           string                   `json:"Image"`
	State           ContainerState           `json:"State"`
	Ports           []ContainerPort          `json:"Ports"`
	Labels          map[string]string        `json:"Labels"`
	Created         string                   `json:"Created"`
	Config          ContainerConfig          `json:"Config"`
	HostConfig      ContainerHostConfig      `json:"HostConfig"`
	Mounts          []ContainerMount         `json:"Mounts"`
	NetworkSettings ContainerNetworkSettings `json:"NetworkSettings"`
}

// ContainerConfig is the security-relevant runtime projection returned by
// docker inspect. Environment values are retained so the native-v2 adapter can
// require the exact credential-free environment inherited from its pinned image.
type ContainerConfig struct {
	Hostname     string                `json:"Hostname"`
	Image        string                `json:"Image"`
	StopSignal   string                `json:"StopSignal"`
	User         string                `json:"User"`
	WorkingDir   string                `json:"WorkingDir"`
	Env          []string              `json:"Env"`
	ExposedPorts map[string]any        `json:"ExposedPorts"`
	Entrypoint   []string              `json:"Entrypoint"`
	Cmd          []string              `json:"Cmd"`
	Labels       map[string]string     `json:"Labels"`
	Healthcheck  *ContainerHealthcheck `json:"Healthcheck"`
}

type ContainerHealthcheck struct {
	Test        []string `json:"Test"`
	Interval    int64    `json:"Interval"`
	Timeout     int64    `json:"Timeout"`
	Retries     int      `json:"Retries"`
	StartPeriod int64    `json:"StartPeriod"`
}

type ContainerHostConfig struct {
	Binds                   []string                          `json:"Binds"`
	Mounts                  []ContainerHostMount              `json:"Mounts"`
	ContainerIDFile         string                            `json:"ContainerIDFile"`
	LogConfig               ContainerLogConfig                `json:"LogConfig"`
	NetworkMode             string                            `json:"NetworkMode"`
	PortBindings            map[string][]ContainerPortBinding `json:"PortBindings"`
	RestartPolicy           ContainerRestartPolicy            `json:"RestartPolicy"`
	AutoRemove              bool                              `json:"AutoRemove"`
	VolumeDriver            string                            `json:"VolumeDriver"`
	VolumesFrom             []string                          `json:"VolumesFrom"`
	ConsoleSize             [2]uint                           `json:"ConsoleSize"`
	CapAdd                  []string                          `json:"CapAdd"`
	CapDrop                 []string                          `json:"CapDrop"`
	CgroupnsMode            string                            `json:"CgroupnsMode"`
	DNS                     []string                          `json:"Dns"`
	DNSOptions              []string                          `json:"DnsOptions"`
	DNSSearch               []string                          `json:"DnsSearch"`
	ExtraHosts              []string                          `json:"ExtraHosts"`
	GroupAdd                []string                          `json:"GroupAdd"`
	IpcMode                 string                            `json:"IpcMode"`
	Cgroup                  string                            `json:"Cgroup"`
	Links                   []string                          `json:"Links"`
	OomScoreAdj             int                               `json:"OomScoreAdj"`
	PidMode                 string                            `json:"PidMode"`
	Privileged              bool                              `json:"Privileged"`
	PublishAllPorts         bool                              `json:"PublishAllPorts"`
	ReadonlyRootfs          bool                              `json:"ReadonlyRootfs"`
	SecurityOpt             []string                          `json:"SecurityOpt"`
	UTSMode                 string                            `json:"UTSMode"`
	UsernsMode              string                            `json:"UsernsMode"`
	ShmSize                 int64                             `json:"ShmSize"`
	Runtime                 string                            `json:"Runtime"`
	Isolation               string                            `json:"Isolation"`
	CPUShares               int64                             `json:"CpuShares"`
	Memory                  int64                             `json:"Memory"`
	NanoCPUs                int64                             `json:"NanoCpus"`
	CgroupParent            string                            `json:"CgroupParent"`
	BlkioWeight             uint16                            `json:"BlkioWeight"`
	BlkioWeightDevice       []ContainerWeightDevice           `json:"BlkioWeightDevice"`
	BlkioDeviceReadBps      []ContainerThrottleDevice         `json:"BlkioDeviceReadBps"`
	BlkioDeviceWriteBps     []ContainerThrottleDevice         `json:"BlkioDeviceWriteBps"`
	BlkioDeviceReadIOps     []ContainerThrottleDevice         `json:"BlkioDeviceReadIOps"`
	BlkioDeviceWriteIOps    []ContainerThrottleDevice         `json:"BlkioDeviceWriteIOps"`
	CPUPeriod               int64                             `json:"CpuPeriod"`
	CPUQuota                int64                             `json:"CpuQuota"`
	CPURealtimePeriod       int64                             `json:"CpuRealtimePeriod"`
	CPURealtimeRuntime      int64                             `json:"CpuRealtimeRuntime"`
	CpusetCPUs              string                            `json:"CpusetCpus"`
	CpusetMems              string                            `json:"CpusetMems"`
	Devices                 []ContainerDeviceMapping          `json:"Devices"`
	DeviceCgroupRules       []string                          `json:"DeviceCgroupRules"`
	DeviceRequests          []ContainerDeviceRequest          `json:"DeviceRequests"`
	MemoryReservation       int64                             `json:"MemoryReservation"`
	MemorySwap              int64                             `json:"MemorySwap"`
	MemorySwappiness        *int64                            `json:"MemorySwappiness"`
	OomKillDisable          *bool                             `json:"OomKillDisable"`
	PidsLimit               *int64                            `json:"PidsLimit"`
	Ulimits                 []ContainerUlimit                 `json:"Ulimits"`
	CPUCount                int64                             `json:"CpuCount"`
	CPUPercent              int64                             `json:"CpuPercent"`
	IOMaximumIOps           uint64                            `json:"IOMaximumIOps"`
	IOMaximumBandwidth      uint64                            `json:"IOMaximumBandwidth"`
	MaskedPaths             []string                          `json:"MaskedPaths"`
	ReadonlyPaths           []string                          `json:"ReadonlyPaths"`
	Sysctls                 map[string]string                 `json:"Sysctls"`
	Init                    *bool                             `json:"Init"`
	UnknownInspectionFields []string                          `json:"-"`
}

// UnmarshalJSON retains fields unknown to this typed projection. Native
// lifecycle validators can then reject a daemon inspection surface they do
// not understand instead of silently ignoring a future privilege control.
func (config *ContainerHostConfig) UnmarshalJSON(data []byte) error {
	type hostConfigAlias ContainerHostConfig
	var decoded hostConfigAlias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	unknown, err := unknownInspectionFields(data, reflect.TypeOf(decoded))
	if err != nil {
		return err
	}
	*config = ContainerHostConfig(decoded)
	config.UnknownInspectionFields = unknown
	return nil
}

// ContainerHostMount is one HostConfig.Mounts request. Some Compose releases
// (for example 2.26 on Debian 13) request named volumes through the mount API
// instead of Binds; the option objects stay raw so validators can require them
// to be empty.
type ContainerHostMount struct {
	Type                    string          `json:"Type"`
	Source                  string          `json:"Source"`
	Target                  string          `json:"Target"`
	ReadOnly                bool            `json:"ReadOnly"`
	Consistency             string          `json:"Consistency"`
	BindOptions             json.RawMessage `json:"BindOptions"`
	VolumeOptions           json.RawMessage `json:"VolumeOptions"`
	ImageOptions            json.RawMessage `json:"ImageOptions"`
	TmpfsOptions            json.RawMessage `json:"TmpfsOptions"`
	ClusterOptions          json.RawMessage `json:"ClusterOptions"`
	UnknownInspectionFields []string        `json:"-"`
}

func (mount *ContainerHostMount) UnmarshalJSON(data []byte) error {
	type hostMountAlias ContainerHostMount
	var decoded hostMountAlias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	unknown, err := unknownInspectionFields(data, reflect.TypeOf(decoded))
	if err != nil {
		return err
	}
	*mount = ContainerHostMount(decoded)
	mount.UnknownInspectionFields = unknown
	return nil
}

func unknownInspectionFields(data []byte, projection reflect.Type) ([]string, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	known := make(map[string]struct{})
	for index := 0; index < projection.NumField(); index++ {
		name := strings.Split(projection.Field(index).Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			known[name] = struct{}{}
		}
	}
	var unknown []string
	for name := range raw {
		if _, ok := known[name]; !ok {
			unknown = append(unknown, name)
		}
	}
	slices.Sort(unknown)
	return unknown, nil
}

type ContainerLogConfig struct {
	Type   string            `json:"Type"`
	Config map[string]string `json:"Config"`
}

type ContainerWeightDevice struct {
	Path   string `json:"Path"`
	Weight uint16 `json:"Weight"`
}

type ContainerThrottleDevice struct {
	Path string `json:"Path"`
	Rate uint64 `json:"Rate"`
}

type ContainerDeviceMapping struct {
	PathOnHost        string `json:"PathOnHost"`
	PathInContainer   string `json:"PathInContainer"`
	CgroupPermissions string `json:"CgroupPermissions"`
}

type ContainerDeviceRequest struct {
	Driver       string            `json:"Driver"`
	Count        int               `json:"Count"`
	DeviceIDs    []string          `json:"DeviceIDs"`
	Capabilities [][]string        `json:"Capabilities"`
	Options      map[string]string `json:"Options"`
}

type ContainerUlimit struct {
	Name string `json:"Name"`
	Hard int64  `json:"Hard"`
	Soft int64  `json:"Soft"`
}

type ContainerPortBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

type ContainerRestartPolicy struct {
	Name              string `json:"Name"`
	MaximumRetryCount int    `json:"MaximumRetryCount"`
}

type ContainerMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	RW          bool   `json:"RW"`
	Propagation string `json:"Propagation"`
}

type ContainerNetworkSettings struct {
	Networks map[string]ContainerNetwork `json:"Networks"`
}

type ContainerNetwork struct {
	NetworkID string `json:"NetworkID"`
}

// NetworkInfo is the exact isolation projection returned by docker network
// inspect for a rendered local-only network.
type NetworkInfo struct {
	ID         string                      `json:"Id"`
	Name       string                      `json:"Name"`
	Internal   bool                        `json:"Internal"`
	Containers map[string]NetworkContainer `json:"Containers"`
}

type NetworkContainer struct {
	Name string `json:"Name"`
}

// ContainerState represents container state
type ContainerState struct {
	Status     string       `json:"Status"`
	Running    bool         `json:"Running"`
	Paused     bool         `json:"Paused"`
	Restarting bool         `json:"Restarting"`
	ExitCode   int          `json:"ExitCode"`
	OOMKilled  bool         `json:"OOMKilled"`
	Error      string       `json:"Error"`
	StartedAt  time.Time    `json:"StartedAt"`
	FinishedAt time.Time    `json:"FinishedAt"`
	Health     *HealthState `json:"Health,omitempty"`
}

// HealthState represents container health
type HealthState struct {
	Status string `json:"Status"`
}

// ContainerPort represents a container port
type ContainerPort struct {
	PrivatePort int    `json:"PrivatePort"`
	PublicPort  int    `json:"PublicPort"`
	Type        string `json:"Type"`
}
