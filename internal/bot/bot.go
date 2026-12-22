package bot

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Tnze/go-mc/chat"
	pk "github.com/Tnze/go-mc/net/packet"
	mcbot "github.com/reallyoldfogie/mc-bot-go/bot"
	"github.com/reallyoldfogie/mc-bot-go/bot/basic"
	"github.com/reallyoldfogie/mc-bot-go/bot/msg"
	"github.com/reallyoldfogie/mc-bot-go/bot/playerlist"
	"github.com/reallyoldfogie/mc-protocol-go/data/versions"
	sb "github.com/reallyoldfogie/mc-protocol-go/data/1.21.11/play/serverbound"

	"stellar-bot-go/internal/auth"
)

// Options 是一只假人的连接参数。
type Options struct {
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Username      string `json:"username"`
	Password      string `json:"password,omitempty"`
	Register      bool   `json:"register,omitempty"`
	AuthMode      string `json:"authMode,omitempty"` // offline | littleskin
	LSAccount     string `json:"lsAccount,omitempty"`
	LSPassword    string `json:"lsPassword,omitempty"`
	AutoLogin     *bool  `json:"autoLogin,omitempty"`
	Reconnect     bool   `json:"reconnect,omitempty"`
}

type Pos struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	Z float64 `json:"z"`
}

// Snapshot 是给前端看的一只假人的状态。
type Snapshot struct {
	Name        string `json:"name"`
	Status      string `json:"status"` // connecting | online | offline | error
	Error       string `json:"error,omitempty"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	AuthMode    string `json:"authMode"`
	Pos         Pos    `json:"pos"`
	LastChat    string `json:"lastChat,omitempty"`
	ConnectedAt int64  `json:"connectedAt,omitempty"`
}

// Bot 是一只客户端假人。
type Bot struct {
	mu       sync.Mutex
	opts     Options
	account  auth.Account
	client   mcbot.Client
	chatMgr  *msg.Manager
	player   basic.Player
	status   string
	lastErr  string
	pos      Pos
	lastChat string
	connectedAt int64
	cancel   context.CancelFunc
	done     chan struct{}
}

func New(opts Options) *Bot {
	if opts.Port == 0 {
		opts.Port = 25565
	}
	if opts.AuthMode == "" {
		opts.AuthMode = "offline"
	}
	return &Bot{opts: opts, status: "connecting"}
}

func (b *Bot) Name() string { return b.opts.Username }

func (b *Bot) Snapshot() Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Snapshot{
		Name: b.opts.Username, Status: b.status, Error: b.lastErr,
		Host: b.opts.Host, Port: b.opts.Port, AuthMode: b.opts.AuthMode,
		Pos: b.pos, LastChat: b.lastChat, ConnectedAt: b.connectedAt,
	}
}

func (b *Bot) setStatus(status, errMsg string) {
	b.mu.Lock()
	b.status = status
	if errMsg != "" {
		b.lastErr = errMsg
	}
	b.mu.Unlock()
}

func (b *Bot) addr() string {
	return net.JoinHostPort(b.opts.Host, strconv.Itoa(b.opts.Port))
}

func (b *Bot) autoLogin() bool {
	return b.opts.AutoLogin == nil || *b.opts.AutoLogin
}

// Start 在后台连接服务器；失败时状态变成 error，不阻塞调用方。
func (b *Bot) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	b.mu.Lock()
	b.cancel = cancel
	b.done = make(chan struct{})
	b.mu.Unlock()
	go func() {
		defer close(b.done)
		for {
			err := b.connectOnce(ctx)
			if ctx.Err() != nil {
				b.setStatus("offline", "")
				return
			}
			if err != nil {
				b.setStatus("error", err.Error())
			} else {
				b.setStatus("offline", "")
			}
			if !b.opts.Reconnect || ctx.Err() != nil {
				return
			}
			select {
			case <-ctx.Done():
				b.setStatus("offline", "")
				return
			case <-time.After(3 * time.Second):
			}
			b.setStatus("connecting", "")
		}
	}()
}

func (b *Bot) connectOnce(ctx context.Context) error {
	account, err := b.resolveAccount()
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.account = account
	b.mu.Unlock()

	pktMgr := versions.GetPacketMgrForVersion("1.21.11")
	c := mcbot.NewClient(pktMgr)
	c.SetAuth(mcbot.Auth{
		Name:          account.Name,
		UUID:          account.UUID,
		AccessToken:   account.AccessToken,
		SessionServer: account.SessionServer,
	})

	var player basic.Player
	events := basic.EventsListener{
		GameStart: func() error {
			b.mu.Lock()
			b.status = "online"
			b.lastErr = ""
			b.connectedAt = time.Now().UnixMilli()
			b.mu.Unlock()
			go b.positionLoop(ctx, c)
			if b.autoLogin() && b.opts.Password != "" {
				go b.loginFlow(ctx)
			}
			return nil
		},
		Disconnect: func(reason chat.Message) error {
			b.setStatus("offline", "disconnected: "+reason.String())
			return nil
		},
		Teleported: func(x, y, z float64, yaw, pitch float32, flags byte, teleportID int32) error {
			b.mu.Lock()
			b.pos = Pos{X: x, Y: y, Z: z}
			b.mu.Unlock()
			if player != nil {
				return player.AcceptTeleportation(pk.VarInt(teleportID))
			}
			return nil
		},
		Death: func() error {
			if player != nil {
				return player.Respawn()
			}
			return nil
		},
	}
	player = basic.NewPlayer(c, basic.DefaultSettings, events, pktMgr)
	pl := playerlist.New(c, pktMgr)
	chatMgr := msg.New(c, player, pl, msg.EventsHandler{
		SystemChat: func(m chat.Message, overlay bool) error {
			b.onChat(m.String())
			return nil
		},
		DisguisedChat: func(m chat.Message) error {
			b.onChat(m.String())
			return nil
		},
	}, pktMgr)

	b.mu.Lock()
	b.client = c
	b.player = player
	b.chatMgr = chatMgr
	b.status = "connecting"
	b.lastErr = ""
	b.mu.Unlock()

	if err := c.JoinServer(ctx, b.addr()); err != nil {
		_ = c.Close()
		return fmt.Errorf("连接 %s 失败: %w", b.addr(), err)
	}
	err = c.HandleGame(ctx)
	_ = c.Close()
	if err != nil && ctx.Err() == nil && !strings.Contains(err.Error(), "interrupt") {
		return err
	}
	return nil
}

func (b *Bot) resolveAccount() (auth.Account, error) {
	switch b.opts.AuthMode {
	case "littleskin":
		if strings.TrimSpace(b.opts.LSAccount) != "" && b.opts.LSPassword != "" {
			return auth.LittleSkin(b.opts.LSAccount, b.opts.LSPassword)
		}
		if b.opts.Username == "" {
			return auth.Account{}, fmt.Errorf("LittleSkin 需要账号密码或角色名")
		}
		// 允许用 LittleSkin 角色名 + 密码登录
		acc, err := auth.LittleSkin(b.opts.Username, b.opts.LSPassword)
		if err != nil {
			return auth.Account{}, err
		}
		return acc, nil
	default:
		return auth.Offline(b.opts.Username), nil
	}
}

func (b *Bot) loginFlow(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(900 * time.Millisecond):
	}
	if b.opts.Register {
		_ = b.SendCommand("register " + b.opts.Password + " " + b.opts.Password)
		select {
		case <-ctx.Done():
			return
		case <-time.After(400 * time.Millisecond):
		}
	}
	_ = b.SendCommand("login " + b.opts.Password)
}

func (b *Bot) positionLoop(ctx context.Context, c mcbot.Client) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.mu.Lock()
			pos := b.pos
			b.mu.Unlock()
			pkt := sb.NewPosition()
			pkt.X = pk.Double(pos.X)
			pkt.Y = pk.Double(pos.Y)
			pkt.Z = pk.Double(pos.Z)
			pkt.Flags.SetOnGround(true)
			if err := c.Conn().WritePacket(pkt.Marshal()); err != nil {
				return
			}
		}
	}
}

func (b *Bot) onChat(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	b.mu.Lock()
	b.lastChat = text
	b.mu.Unlock()
}

func (b *Bot) SendCommand(command string) error {
	b.mu.Lock()
	cm := b.chatMgr
	b.mu.Unlock()
	if cm == nil {
		return fmt.Errorf("假人尚未进入游戏")
	}
	return cm.SendCommand(command)
}

func (b *Bot) SendChat(text string) error {
	b.mu.Lock()
	cm := b.chatMgr
	b.mu.Unlock()
	if cm == nil {
		return fmt.Errorf("假人尚未进入游戏")
	}
	return cm.SendMessage(text)
}

// Stop 主动断开。
func (b *Bot) Stop() {
	b.mu.Lock()
	cancel := b.cancel
	c := b.client
	done := b.done
	b.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if c != nil {
		_ = c.Close()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
	b.setStatus("offline", "")
}
